//go:build integration

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm/logger"

	"example.com/roombooking/internal/infrastructure/config"
	"example.com/roombooking/internal/infrastructure/database"
	"example.com/roombooking/internal/testutil"
)

// Boots the real app (buildApp) on a real database with the real SQL migrations
// and talks to it over HTTP. LOCAL DATABASES ONLY: the schema is dropped and
// recreated on every run. DSNs come from TEST_PG_DSN / TEST_MYSQL_DSN /
// TEST_MARIADB_DSN (see the Makefile for the required lock-timeout parameters);
// an engine whose variable is unset is skipped.
//
//	go test -tags=integration ./cmd/...
type engine struct {
	name    string
	envDSN  string
	driver  string
	migDir  string
	mariaDB bool
}

var engines = []engine{
	{"postgres", "TEST_PG_DSN", database.DriverPostgres, "postgres", false},
	{"mysql", "TEST_MYSQL_DSN", database.DriverMySQL, "mysql", false},
	{"mariadb", "TEST_MARIADB_DSN", database.DriverMySQL, "mysql", true},
}

func forEachEngine(t *testing.T, fn func(t *testing.T, baseURL string)) {
	t.Helper()
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			dsn := os.Getenv(e.envDSN)
			if dsn == "" {
				t.Skipf("%s not set", e.envDSN)
			}
			fn(t, startApp(t, e, dsn))
		})
	}
}

// startApp migrates the database (down, then up), serves the real app on a
// random local port and returns its base URL.
func startApp(t *testing.T, e engine, dsn string) string {
	t.Helper()
	db, err := database.Open(database.Config{
		Driver: e.driver, DSN: dsn, MaxOpenConns: 40, MaxIdleConns: 40, Logger: logger.Discard,
	})
	if err != nil {
		t.Fatalf("open %s: %v", e.name, err)
	}
	dir := migrationsDir(t, e)
	testutil.ApplyDownMigrations(t, db, dir)
	testutil.ApplyMigrations(t, db, dir)

	loc, err := time.LoadLocation("Asia/Bangkok")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	readyDB, err := database.OpenReadiness(database.Config{Driver: e.driver, DSN: dsn})
	if err != nil {
		t.Fatalf("open readiness pool: %v", err)
	}
	app := buildApp(log, db, readyDB, config.Config{DefaultTZ: loc})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- app.Listener(ln) }()
	t.Cleanup(func() {
		if err := app.Shutdown(); err != nil {
			t.Errorf("shutdown: %v", err)
		}
		<-done
		if err := readyDB.Close(); err != nil {
			t.Errorf("close readiness db: %v", err)
		}
		if sqlDB, err := db.DB(); err == nil {
			if err := sqlDB.Close(); err != nil {
				t.Errorf("close db: %v", err)
			}
		}
	})
	return "http://" + ln.Addr().String()
}

// migrationsDir mirrors the gormrepo suite: MariaDB has no utf8mb4_0900_ai_ci,
// so its files are copied with the documented substitution.
func migrationsDir(tb testing.TB, e engine) string {
	tb.Helper()
	src := filepath.Join("..", "..", "migrations", e.migDir)
	if !e.mariaDB {
		return src
	}
	dst := tb.TempDir()
	files, err := filepath.Glob(filepath.Join(src, "*.sql"))
	if err != nil || len(files) == 0 {
		tb.Fatalf("migrations not found in %s: %v", src, err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			tb.Fatal(err)
		}
		out := strings.ReplaceAll(string(raw), "utf8mb4_0900_ai_ci", "utf8mb4_unicode_ci")
		if err := os.WriteFile(filepath.Join(dst, filepath.Base(f)), []byte(out), 0o600); err != nil {
			tb.Fatal(err)
		}
	}
	return dst
}

type resp struct {
	status int
	header http.Header
	body   []byte
}

func call(tb testing.TB, method, url string, body any) resp {
	tb.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			tb.Error(err)
			return resp{}
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		tb.Error(err)
		return resp{}
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		tb.Errorf("%s %s: %v", method, url, err)
		return resp{}
	}
	defer func() { _ = r.Body.Close() }()
	b, _ := io.ReadAll(r.Body)
	return resp{status: r.StatusCode, header: r.Header, body: b}
}

func (r resp) json(tb testing.TB) map[string]any {
	tb.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.body, &m); err != nil {
		tb.Fatalf("response not JSON (%d): %s", r.status, r.body)
	}
	return m
}

func mustStatus(tb testing.TB, r resp, want int) {
	tb.Helper()
	if r.status != want {
		tb.Fatalf("status = %d, want %d; body %s", r.status, want, r.body)
	}
}

// slotDay returns a UTC day two days ahead, so every slot on it is in the future.
func slotDay() time.Time {
	return time.Now().UTC().Add(48 * time.Hour).Truncate(24 * time.Hour)
}

func createRoom(t *testing.T, base, name string) int64 {
	t.Helper()
	r := call(t, "POST", base+"/api/v1/rooms", map[string]any{"name": name, "capacity": 10})
	mustStatus(t, r, 201)
	return int64(r.json(t)["id"].(float64))
}

func bookingBody(name string, start, end time.Time) map[string]any {
	return map[string]any{
		"booker_name": name,
		"start_time":  start.Format(time.RFC3339),
		"end_time":    end.Format(time.RFC3339),
	}
}

// AC-5.7: probes and the full happy path on the real database.
func TestAPI_HappyPath(t *testing.T) {
	forEachEngine(t, func(t *testing.T, base string) {
		mustStatus(t, call(t, "GET", base+"/healthz", nil), 204)
		mustStatus(t, call(t, "GET", base+"/readyz", nil), 204)

		roomID := createRoom(t, base, "Alpha")
		bookings := fmt.Sprintf("%s/api/v1/rooms/%d/bookings", base, roomID)
		day := slotDay()
		start, end := day.Add(9*time.Hour), day.Add(10*time.Hour)

		r := call(t, "POST", bookings, bookingBody("Somchai", start, end))
		mustStatus(t, r, 201)
		created := r.json(t)
		id := int64(created["id"].(float64))
		if created["status"] != "active" || created["start_time"] != start.Format(time.RFC3339) {
			t.Errorf("unexpected booking: %s", r.body)
		}
		if loc := r.header.Get("Location"); loc != fmt.Sprintf("/api/v1/bookings/%d", id) {
			t.Errorf("Location = %q", loc)
		}

		// Overlap is refused; the 409 leaks nothing about the existing booking.
		r = call(t, "POST", bookings, bookingBody("Other", start.Add(30*time.Minute), end.Add(30*time.Minute)))
		mustStatus(t, r, 409)
		if r.json(t)["type"] != "/problems/booking-conflict" || strings.Contains(string(r.body), "Somchai") {
			t.Errorf("bad conflict body: %s", r.body)
		}

		list := fmt.Sprintf("%s?date=%s&tz=UTC", bookings, day.Format("2006-01-02"))
		r = call(t, "GET", list, nil)
		mustStatus(t, r, 200)
		if data := r.json(t)["data"].([]any); len(data) != 1 {
			t.Fatalf("day list = %s, want 1 booking", r.body)
		}

		cancelURL := fmt.Sprintf("%s/api/v1/bookings/%d/cancellation", base, id)
		mustStatus(t, call(t, "POST", cancelURL, map[string]any{"booker_name": "someone else"}), 403)
		r = call(t, "POST", cancelURL, map[string]any{"booker_name": "somchai"})
		mustStatus(t, r, 200)
		if r.json(t)["status"] != "cancelled" {
			t.Errorf("not cancelled: %s", r.body)
		}

		r = call(t, "GET", list, nil)
		mustStatus(t, r, 200)
		if data := r.json(t)["data"].([]any); len(data) != 0 {
			t.Fatalf("day list after cancel = %s, want empty", r.body)
		}

		// The slot is free again.
		mustStatus(t, call(t, "POST", bookings, bookingBody("Other", start, end)), 201)
	})
}

// AC-5.5, 5.7, 5.9: 20 simultaneous HTTP creates of the same slot -> one 201, nineteen 409, no 5xx.
func TestAPI_ConcurrentSameSlot(t *testing.T) {
	forEachEngine(t, func(t *testing.T, base string) {
		roomID := createRoom(t, base, "Hot room")
		url := fmt.Sprintf("%s/api/v1/rooms/%d/bookings", base, roomID)
		day := slotDay()
		start, end := day.Add(9*time.Hour), day.Add(10*time.Hour)

		const n = 20
		results := make([]resp, n)
		gate := make(chan struct{})
		var ready, wg sync.WaitGroup
		for i := range n {
			ready.Add(1)
			wg.Add(1)
			go func() {
				defer wg.Done()
				body := bookingBody(fmt.Sprintf("booker-%02d", i), start, end)
				ready.Done()
				<-gate
				results[i] = call(t, "POST", url, body)
			}()
		}
		ready.Wait()
		close(gate)
		wg.Wait()

		counts := map[int]int{}
		for _, r := range results {
			counts[r.status]++
			if r.status >= 500 {
				t.Errorf("5xx response: %d %s", r.status, r.body)
			}
			if r.status == 409 {
				if r.json(t)["type"] != "/problems/booking-conflict" || strings.Contains(string(r.body), "booker-") {
					t.Errorf("bad conflict body: %s", r.body)
				}
			}
		}
		if counts[201] != 1 || counts[409] != n-1 || len(counts) != 2 {
			keys := make([]int, 0, len(counts))
			for k := range counts {
				keys = append(keys, k)
			}
			sort.Ints(keys)
			t.Fatalf("status counts = %v (keys %v), want {201:1, 409:%d}", counts, keys, n-1)
		}

		r := call(t, "GET", fmt.Sprintf("%s?date=%s&tz=UTC", url, day.Format("2006-01-02")), nil)
		mustStatus(t, r, 200)
		if data := r.json(t)["data"].([]any); len(data) != 1 {
			t.Errorf("active bookings after race = %d, want 1", len(data))
		}
	})
}
