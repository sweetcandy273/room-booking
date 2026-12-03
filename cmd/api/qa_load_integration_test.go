//go:build integration

package main

import (
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"runtime"
	"runtime/pprof"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm/logger"

	"example.com/roombooking/internal/infrastructure/config"
	"example.com/roombooking/internal/infrastructure/database"
)

// Local load test (QA). Needs a PostgreSQL that already holds the schema. It does not
// touch the schema; it creates QA_ROOMS (default 200) uniquely named rooms through the API
// in setup. Skipped unless QA_LOAD=1.
//
//	QA_LOAD=1 QA_PG_DSN=... [QA_LOAD_URL=http://127.0.0.1:18080] [QA_RATE=200 QA_DURATION=30s QA_HOT=50 QA_ROOMS=200]
//
// Without QA_LOAD_URL the app runs in-process (same buildApp, pool 25) so the
// sql.DB pool stats (wait_count) can be read; with it the generator drives an external binary.
type stat struct {
	mu  sync.Mutex
	lat []time.Duration
	st  map[int]int
}

func (s *stat) add(d time.Duration, code int) {
	s.mu.Lock()
	s.lat = append(s.lat, d)
	if s.st == nil {
		s.st = map[int]int{}
	}
	s.st[code]++
	s.mu.Unlock()
}

func (s *stat) report(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.lat) == 0 {
		return name + ": no samples"
	}
	l := append([]time.Duration(nil), s.lat...)
	sort.Slice(l, func(i, j int) bool { return l[i] < l[j] })
	p := func(q float64) float64 { return float64(l[int(float64(len(l)-1)*q)].Microseconds()) / 1000 }
	return fmt.Sprintf("LOAD %-14s n=%-6d p50=%.1fms p95=%.1fms p99=%.1fms max=%.1fms statuses=%v", name, len(l), p(0.5), p(0.95), p(0.99), float64(l[len(l)-1].Microseconds())/1000, s.st)
}

func envInt(k string, d int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return v
	}
	return d
}

func TestQA_Load(t *testing.T) {
	if os.Getenv("QA_LOAD") != "1" {
		t.Skip("QA_LOAD=1 not set")
	}
	base := os.Getenv("QA_LOAD_URL")
	var sqlDBStats func() string
	if base == "" {
		dsn := os.Getenv("QA_PG_DSN")
		if dsn == "" {
			t.Skip("QA_PG_DSN not set")
		}
		db, err := database.Open(database.Config{Driver: database.DriverPostgres, DSN: dsn, MaxOpenConns: 25, MaxIdleConns: 25, ConnMaxLifetime: 30 * time.Minute, Logger: logger.Discard})
		if err != nil {
			t.Fatal(err)
		}
		readyDB, err := database.OpenReadiness(database.Config{Driver: database.DriverPostgres, DSN: dsn})
		if err != nil {
			t.Fatal(err)
		}
		loc, _ := time.LoadLocation("Asia/Bangkok")
		app := buildApp(slog.New(slog.NewTextHandler(io.Discard, nil)), db, readyDB, config.Config{DefaultTZ: loc, RequestTimeout: 5 * time.Second})
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go func() { _ = app.Listener(ln) }()
		t.Cleanup(func() { _ = app.Shutdown() })
		base = "http://" + ln.Addr().String()
		sqlDB, _ := db.DB()
		sqlDBStats = func() string {
			s := sqlDB.Stats()
			return fmt.Sprintf("POOL max_open=%d open=%d in_use=%d idle=%d wait_count=%d wait_duration=%s", s.MaxOpenConnections, s.OpenConnections, s.InUse, s.Idle, s.WaitCount, s.WaitDuration)
		}
	}
	rate := envInt("QA_RATE", 200)
	dur, _ := time.ParseDuration(envOr("QA_DURATION", "30s"))
	hot := envInt("QA_HOT", 0)
	hotMode := envOr("QA_HOT_MODE", "overlap") // overlap | distinct
	runTag := time.Now().UnixNano()
	roomIDs := make([]int64, envInt("QA_ROOMS", 200))
	for i := range roomIDs {
		roomIDs[i] = createRoom(t, base, fmt.Sprintf("load-%d-%d", runTag, i))
	}
	hotRoom := roomIDs[0]

	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 512, MaxConnsPerHost: 0}}
	doB := func(method, path, body string) (int, time.Duration, string) {
		req, _ := http.NewRequest(method, base+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		t0 := time.Now()
		resp, err := client.Do(req)
		if err != nil {
			return 0, time.Since(t0), ""
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, time.Since(t0), string(raw)
	}
	do := func(method, path, body string) (int, time.Duration) {
		c, d, _ := doB(method, path, body)
		return c, d
	}
	bookBody := func(who string, s time.Time, d time.Duration) string {
		return fmt.Sprintf(`{"booker_name":"%s","start_time":"%s","end_time":"%s"}`, who, s.UTC().Format(time.RFC3339), s.Add(d).UTC().Format(time.RFC3339))
	}

	var ctr atomic.Int64
	slotBase := time.Now().UTC().AddDate(1, 0, 0).Add(time.Duration(rand.IntN(3000)) * 24 * time.Hour).Truncate(24 * time.Hour) // unique future slot space, never seeded
	stats := map[string]*stat{"get_room": {}, "list_rooms": {}, "list_day": {}, "create_booking": {}, "cancel": {}, "hot_create": {}}
	roomSpan := len(roomIDs)

	op := func() {
		r := rand.IntN(100)
		n := ctr.Add(1)
		room := roomIDs[rand.IntN(roomSpan)]
		switch {
		case r < 30:
			c, d := do("GET", fmt.Sprintf("/api/v1/rooms/%d", room), "")
			stats["get_room"].add(d, c)
		case r < 40:
			c, d := do("GET", "/api/v1/rooms?page="+strconv.Itoa(1+rand.IntN(10))+"&page_size=20", "")
			stats["list_rooms"].add(d, c)
		case r < 70:
			day := time.Date(2027, 3, 1+rand.IntN(20), 0, 0, 0, 0, time.UTC).Format("2006-01-02")
			c, d := do("GET", fmt.Sprintf("/api/v1/rooms/%d/bookings?date=%s&tz=UTC", room, day), "")
			stats["list_day"].add(d, c)
		default:
			// unique slot per call: room = n % roomSpan, hour offset = n / roomSpan
			rm := roomIDs[int(n%int64(roomSpan))]
			s := slotBase.Add(time.Duration(n/int64(roomSpan)) * 90 * time.Minute)
			c, d, raw := doB("POST", fmt.Sprintf("/api/v1/rooms/%d/bookings", rm), bookBody("load", s, time.Hour))
			stats["create_booking"].add(d, c)
			if c == 201 && rand.IntN(6) == 0 {
				if i := strings.Index(raw, `"id":`); i >= 0 {
					j := i + 5
					k := j
					for k < len(raw) && raw[k] >= '0' && raw[k] <= '9' {
						k++
					}
					c2, d2 := do("POST", "/api/v1/bookings/"+raw[j:k]+"/cancellation", `{"booker_name":"load"}`)
					stats["cancel"].add(d2, c2)
				}
			}
		}
	}

	deadline := time.Now().Add(dur)
	if f := os.Getenv("QA_DUMP"); f != "" { // goroutine dump 4 s into the run (stall diagnosis)
		go func() {
			time.Sleep(4 * time.Second)
			if w, err := os.Create(f); err == nil {
				_ = pprof.Lookup("goroutine").WriteTo(w, 2)
				_ = w.Close()
			}
		}()
	}
	var wg sync.WaitGroup
	// hot-room closed-loop workers
	var hotSeq atomic.Int64
	hotBase := time.Now().UTC().AddDate(9, 0, 0).Add(time.Duration(rand.IntN(3000)) * 24 * time.Hour).Truncate(24 * time.Hour)
	for i := 0; i < hot; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for time.Now().Before(deadline) {
				var s time.Time
				if hotMode == "distinct" {
					s = hotBase.Add(time.Duration(hotSeq.Add(1)) * 15 * time.Minute)
				} else {
					s = hotBase.Add(time.Duration(rand.IntN(120)) * time.Minute) // 2h window of overlapping starts
				}
				c, d := do("POST", fmt.Sprintf("/api/v1/rooms/%d/bookings", hotRoom), bookBody("hot", s, time.Hour))
				stats["hot_create"].add(d, c)
			}
		}(i)
	}
	// open-loop mixed traffic at fixed rate
	var inflight atomic.Int64
	tick := time.NewTicker(time.Second / time.Duration(rate))
	defer tick.Stop()
	var peak atomic.Int64
	start := time.Now()
	for time.Now().Before(deadline) {
		<-tick.C
		cur := inflight.Add(1)
		if cur > peak.Load() {
			peak.Store(cur)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer inflight.Add(-1)
			op()
		}()
	}
	wg.Wait()
	el := time.Since(start)

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	t.Logf("LOAD config rate=%d rps duration=%s hot_workers=%d hot_mode=%s hot_room=%d target=%s", rate, el.Round(time.Millisecond), hot, hotMode, hotRoom, base)
	all := &stat{st: map[int]int{}}
	total, bad := 0, 0
	for _, name := range []string{"get_room", "list_rooms", "list_day", "create_booking", "cancel", "hot_create"} {
		s := stats[name]
		t.Log(s.report(name))
		if name != "hot_create" {
			all.mu.Lock()
			all.lat = append(all.lat, s.lat...)
			all.mu.Unlock()
		}
		for c, n := range s.st {
			total += n
			if c == 0 || c >= 500 {
				bad += n
			}
		}
	}
	t.Log(all.report("MIXED(all)"))
	t.Logf("LOAD requests_total=%d  5xx_or_transport_errors=%d  error_rate=%.3f%%  peak_inflight_mixed=%d", total, bad, 100*float64(bad)/float64(total), peak.Load())
	if sqlDBStats != nil {
		t.Log("LOAD " + sqlDBStats())
	}
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
