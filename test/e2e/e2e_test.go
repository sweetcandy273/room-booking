//go:build e2e

// Package e2e holds black-box tests that talk HTTP to a running room-booking
// binary. LOCAL/THROWAWAY DATABASES ONLY. Every test creates its own rooms.
//
//	BASE_URL   default http://127.0.0.1:8080
//	E2E_PG_DSN optional pgx DSN of the same (PostgreSQL) database: enables the
//	           tests that seed past bookings or inspect rows directly.
package e2e

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

var (
	base   = envOr("BASE_URL", "http://127.0.0.1:8080")
	client = &http.Client{Timeout: 10 * time.Second}
)

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

type resp struct {
	Status int
	Header http.Header
	Raw    []byte
	JSON   map[string]any
}

func do(t testing.TB, method, path string, body any, hdr ...string) resp {
	t.Helper()
	var rd io.Reader
	ct := ""
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
		ct = "application/json"
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
		ct = "application/json"
	}
	req, err := http.NewRequest(method, base+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		if hdr[i+1] == "" {
			req.Header.Del(hdr[i])
		} else {
			req.Header.Set(hdr[i], hdr[i+1])
		}
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	r := resp{Status: res.StatusCode, Header: res.Header, Raw: raw}
	_ = json.Unmarshal(raw, &r.JSON)
	return r
}

func (r resp) wantStatus(t testing.TB, want int) {
	t.Helper()
	if r.Status != want {
		t.Fatalf("status = %d, want %d; body=%s", r.Status, want, r.Raw)
	}
}

// wantProblem asserts an RFC 9457 error with the given status (and optional type / error field).
func (r resp) wantProblem(t testing.TB, status int, typ, field string) {
	t.Helper()
	r.wantStatus(t, status)
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		t.Fatalf("content-type = %q, want problem+json; body=%s", ct, r.Raw)
	}
	if int(num(r.JSON["status"])) != status || r.JSON["title"] == nil {
		t.Fatalf("problem body malformed: %s", r.Raw)
	}
	if typ != "" && r.JSON["type"] != typ {
		t.Fatalf("type = %v, want %s; body=%s", r.JSON["type"], typ, r.Raw)
	}
	if field != "" {
		found := false
		errs, _ := r.JSON["errors"].([]any)
		for _, e := range errs {
			if m, ok := e.(map[string]any); ok && m["field"] == field {
				found = true
			}
		}
		if !found {
			t.Fatalf("no field error on %q; body=%s", field, r.Raw)
		}
	}
	for _, leak := range []string{"goroutine ", "SELECT ", "pgx", "gorm", ".go:"} {
		if strings.Contains(string(r.Raw), leak) {
			t.Fatalf("problem body leaks %q: %s", leak, r.Raw)
		}
	}
}

func num(v any) float64 { f, _ := v.(float64); return f }

var uniq = struct {
	sync.Mutex
	n int
}{}

func uname(prefix string) string {
	uniq.Lock()
	defer uniq.Unlock()
	uniq.n++
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixNano()%1e9, uniq.n)
}

func newRoom(t testing.TB) int64 {
	t.Helper()
	r := do(t, "POST", "/api/v1/rooms", map[string]any{"name": uname("room"), "capacity": 8})
	r.wantStatus(t, 201)
	return int64(num(r.JSON["id"]))
}

// day returns 00:00 UTC of a future day, distinct per call so tests never share slots.
var dayN int

func futureDay() time.Time {
	uniq.Lock()
	defer uniq.Unlock()
	dayN++
	d := time.Now().UTC().AddDate(0, 0, 10+dayN)
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
}

func at(day time.Time, h, m int) time.Time {
	return day.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
}

func rfc(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func bookPath(room int64) string { return fmt.Sprintf("/api/v1/rooms/%d/bookings", room) }

func book(t testing.TB, room int64, who string, s, e time.Time) resp {
	return do(t, "POST", bookPath(room), map[string]any{"booker_name": who, "start_time": rfc(s), "end_time": rfc(e)})
}

func pgdb(t testing.TB) *sql.DB {
	t.Helper()
	dsn := os.Getenv("E2E_PG_DSN")
	if dsn == "" {
		t.Skip("E2E_PG_DSN not set")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// ---------------------------------------------------------------- probes / generic

func TestProbes(t *testing.T) {
	do(t, "GET", "/healthz", nil).wantStatus(t, 204)
	do(t, "GET", "/readyz", nil).wantStatus(t, 204)
	do(t, "GET", "/api/v1/nope", nil).wantProblem(t, 404, "", "")
	do(t, "DELETE", "/api/v1/rooms/1", nil).wantProblem(t, 405, "", "")
}

func TestGeneric_ContentTypeAndBodyLimit(t *testing.T) {
	// non-JSON body on POST -> 415
	do(t, "POST", "/api/v1/rooms", "name=x", "Content-Type", "text/plain").wantProblem(t, 415, "", "")
	// compressed body -> 415
	do(t, "POST", "/api/v1/rooms", `{"name":"x","capacity":1}`, "Content-Encoding", "gzip").wantProblem(t, 415, "", "")
	// body over 64 KB -> 413
	big := `{"name":"` + strings.Repeat("a", 70*1024) + `","capacity":1}`
	do(t, "POST", "/api/v1/rooms", big).wantProblem(t, 413, "", "")
	// request id echoed/generated
	r := do(t, "GET", "/healthz", nil)
	if r.Header.Get("X-Request-Id") == "" {
		t.Fatal("no X-Request-Id")
	}
}

// ---------------------------------------------------------------- US-1 rooms

func TestRooms_Create(t *testing.T) {
	n := uname("Alpha")
	r := do(t, "POST", "/api/v1/rooms", map[string]any{"name": "  " + n + "  ", "capacity": 10})
	r.wantStatus(t, 201) // AC-1.1, AC-1.2
	id := int64(num(r.JSON["id"]))
	if r.JSON["name"] != n || num(r.JSON["capacity"]) != 10 || r.JSON["created_at"] == nil {
		t.Fatalf("body: %s", r.Raw)
	}
	if loc := r.Header.Get("Location"); loc != fmt.Sprintf("/api/v1/rooms/%d", id) {
		t.Fatalf("Location = %q", loc)
	}
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content-type %q", ct)
	}
	// AC-1.6 duplicates (case-insensitive, trimmed)
	do(t, "POST", "/api/v1/rooms", map[string]any{"name": strings.ToLower(n), "capacity": 5}).wantProblem(t, 409, "/problems/room-name-taken", "")
	do(t, "POST", "/api/v1/rooms", map[string]any{"name": " " + strings.ToUpper(n) + " ", "capacity": 5}).wantProblem(t, 409, "/problems/room-name-taken", "")
}

func TestRooms_CreateValidation(t *testing.T) {
	u := uname("l")
	long100 := u + strings.Repeat("x", 100-len(u))
	cases := []struct {
		name   string
		body   any
		status int
		field  string
	}{
		{"AC-1.3 empty name", `{"name":"","capacity":5}`, 422, "name"},
		{"AC-1.3 blank name", `{"name":"   ","capacity":5}`, 422, "name"},
		{"AC-1.3 101 runes", map[string]any{"name": strings.Repeat("ก", 101), "capacity": 5}, 422, "name"},
		{"AC-1.4 cap 0", `{"name":"v1","capacity":0}`, 422, "capacity"},
		{"AC-1.4 cap -5", `{"name":"v1","capacity":-5}`, 422, "capacity"},
		{"AC-1.4 cap 1001", `{"name":"v1","capacity":1001}`, 422, "capacity"},
		{"AC-1.5 cap missing", `{"name":"v1"}`, 422, "capacity"},
		{"AC-1.5 cap string", `{"name":"v1","capacity":"ten"}`, 400, ""},
		{"AC-1.5 cap float", `{"name":"v1","capacity":10.5}`, 400, ""},
		{"AC-1.8 invalid json", `{"name":`, 400, ""},
		{"unknown field", `{"name":"v1","capacity":1,"x":1}`, 400, ""},
		{"trailing data", `{"name":"v1","capacity":1} {}`, 400, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			do(t, "POST", "/api/v1/rooms", c.body).wantProblem(t, c.status, "", c.field)
		})
	}
	// boundaries accepted
	do(t, "POST", "/api/v1/rooms", map[string]any{"name": long100, "capacity": 1}).wantStatus(t, 201) // 100 chars, cap 1 (may 409 on rerun; fresh db expected)
	do(t, "POST", "/api/v1/rooms", map[string]any{"name": uname("cap1000"), "capacity": 1000}).wantStatus(t, 201)
}

func TestRooms_ConcurrentSameName(t *testing.T) { // AC-1.7
	name := uname("race")
	var mu sync.Mutex
	got := map[int]int{}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := do(t, "POST", "/api/v1/rooms", map[string]any{"name": name, "capacity": 3})
			mu.Lock()
			got[r.Status]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if got[201] != 1 || got[409] != 19 {
		t.Fatalf("statuses = %v, want 1x201 19x409", got)
	}
}

func TestRooms_Get(t *testing.T) {
	id := newRoom(t)
	r := do(t, "GET", fmt.Sprintf("/api/v1/rooms/%d", id), nil)
	r.wantStatus(t, 200) // AC-2.1
	if int64(num(r.JSON["id"])) != id {
		t.Fatalf("body %s", r.Raw)
	}
	do(t, "GET", "/api/v1/rooms/999999999", nil).wantProblem(t, 404, "", "") // AC-2.2
	for _, bad := range []string{"abc", "0", "-1", "99999999999999999999", "1.5"} {
		do(t, "GET", "/api/v1/rooms/"+bad, nil).wantProblem(t, 400, "", "id") // AC-2.3
	}
}

func TestRooms_List(t *testing.T) {
	// The list is global; to test pagination deterministically create 25 rooms and walk all pages.
	prefix := uname("lst")
	for i := 0; i < 25; i++ {
		do(t, "POST", "/api/v1/rooms", map[string]any{"name": fmt.Sprintf("%s-%02d", prefix, i), "capacity": 2}).wantStatus(t, 201)
	}
	r := do(t, "GET", "/api/v1/rooms", nil)
	r.wantStatus(t, 200)
	data, _ := r.JSON["data"].([]any)
	pg, _ := r.JSON["page"].(map[string]any)
	if len(data) != 20 || num(pg["page"]) != 1 || num(pg["page_size"]) != 20 || num(pg["total"]) < 25 { // AC-3.1
		t.Fatalf("page1: len=%d meta=%v", len(data), pg)
	}
	total := int(num(pg["total"]))
	// walk: ordered by name asc, no dups, total matches
	seen := map[float64]bool{}
	prev := ""
	count := 0
	for p := 1; ; p++ {
		rr := do(t, "GET", fmt.Sprintf("/api/v1/rooms?page=%d&page_size=7", p), nil)
		rr.wantStatus(t, 200)
		d, _ := rr.JSON["data"].([]any)
		if len(d) == 0 {
			break
		}
		for _, it := range d {
			m := it.(map[string]any)
			id := num(m["id"])
			if seen[id] {
				t.Fatalf("duplicate id %v", id)
			}
			seen[id] = true
			n := strings.ToLower(m["name"].(string))
			if n < prev {
				t.Fatalf("order broken: %q after %q", n, prev)
			}
			prev = n
			count++
		}
	}
	if count != total {
		t.Fatalf("walked %d rooms, total=%d", count, total)
	}
	// beyond end -> 200 []
	rr := do(t, "GET", fmt.Sprintf("/api/v1/rooms?page=%d&page_size=100", total/100+5), nil)
	rr.wantStatus(t, 200)
	if d, ok := rr.JSON["data"].([]any); !ok || len(d) != 0 {
		t.Fatalf("beyond-end data = %v (raw %s)", rr.JSON["data"], rr.Raw)
	}
	if !strings.Contains(string(rr.Raw), `"data":[]`) {
		t.Fatalf("data must be [] not null: %s", rr.Raw)
	}
	for _, q := range []string{"page_size=101", "page_size=0", "page=0", "page=abc", "page_size=x", "page=-1"} { // AC-3.3
		do(t, "GET", "/api/v1/rooms?"+q, nil).wantProblem(t, 422, "", "")
	}
	for _, q := range []string{"page_size=100", "page_size=1"} {
		do(t, "GET", "/api/v1/rooms?"+q, nil).wantStatus(t, 200)
	}
}

// ---------------------------------------------------------------- US-4 create booking

func TestBookings_CreateHappy(t *testing.T) {
	room := newRoom(t)
	d := futureDay()
	// +07:00 offset input, AC-4.1 / AC-4.10
	loc := time.FixedZone("x", 7*3600)
	s := at(d, 9, 0)
	r := do(t, "POST", bookPath(room), map[string]any{
		"booker_name": "  Somchai  ",
		"start_time":  s.In(loc).Format(time.RFC3339),
		"end_time":    s.Add(time.Hour).In(loc).Format(time.RFC3339),
	})
	r.wantStatus(t, 201)
	if r.JSON["booker_name"] != "Somchai" || r.JSON["status"] != "active" || int64(num(r.JSON["room_id"])) != room ||
		r.JSON["start_time"] != rfc(s) || r.JSON["end_time"] != rfc(s.Add(time.Hour)) || r.JSON["created_at"] == nil || r.JSON["id"] == nil {
		t.Fatalf("body %s", r.Raw)
	}
	if !strings.HasSuffix(r.JSON["start_time"].(string), "Z") {
		t.Fatalf("not UTC Z: %v", r.JSON["start_time"])
	}
	id := int64(num(r.JSON["id"]))
	if loc := r.Header.Get("Location"); loc != fmt.Sprintf("/api/v1/bookings/%d", id) {
		t.Fatalf("Location %q", loc)
	}
	g := do(t, "GET", fmt.Sprintf("/api/v1/bookings/%d", id), nil)
	g.wantStatus(t, 200)
	do(t, "GET", "/api/v1/bookings/99999999", nil).wantProblem(t, 404, "", "")
	do(t, "GET", "/api/v1/bookings/abc", nil).wantProblem(t, 400, "", "id")
}

func TestBookings_CreateValidation(t *testing.T) {
	room := newRoom(t)
	d := futureDay()
	s := at(d, 9, 0)
	body := func(who, st, en string) map[string]any {
		return map[string]any{"booker_name": who, "start_time": st, "end_time": en}
	}
	cases := []struct {
		name   string
		path   string
		body   any
		status int
		field  string
	}{
		{"AC-4.2 room missing", bookPath(999999999), body("a", rfc(s), rfc(s.Add(time.Hour))), 404, ""},
		{"id invalid", "/api/v1/rooms/abc/bookings", body("a", rfc(s), rfc(s.Add(time.Hour))), 400, "id"},
		{"AC-4.3 no offset start", bookPath(room), body("a", "2030-12-01T09:00:00", "2030-12-01T10:00:00Z"), 422, "start_time"},
		{"AC-4.3 not rfc3339", bookPath(room), body("a", "tomorrow", rfc(s)), 422, "start_time"},
		{"AC-4.3 end no offset", bookPath(room), body("a", rfc(s), "2030-12-01T10:00:00"), 422, "end_time"},
		{"AC-4.3 non-string time", bookPath(room), `{"booker_name":"a","start_time":123,"end_time":"x"}`, 400, ""},
		{"AC-4.4 end == start", bookPath(room), body("a", rfc(s), rfc(s)), 422, ""},
		{"AC-4.4 end < start", bookPath(room), body("a", rfc(s), rfc(s.Add(-time.Hour))), 422, ""},
		{"AC-4.5 14m59s", bookPath(room), body("a", rfc(s), s.Add(14*time.Minute+59*time.Second).Format(time.RFC3339)), 422, ""},
		{"AC-4.5 14m", bookPath(room), body("a", rfc(s), rfc(s.Add(14*time.Minute))), 422, "end_time"},
		{"AC-4.6 4h1m", bookPath(room), body("a", rfc(s), rfc(s.Add(4*time.Hour+time.Minute))), 422, "end_time"},
		{"AC-4.6 4h00m01s", bookPath(room), body("a", rfc(s), s.Add(4*time.Hour+time.Second).Format(time.RFC3339)), 422, ""},
		{"AC-4.7 past start", bookPath(room), body("a", rfc(time.Now().UTC().Add(-2*time.Hour).Truncate(time.Minute)), rfc(time.Now().UTC().Add(-time.Hour).Truncate(time.Minute))), 422, "start_time"},
		{"AC-4.7 past via offset", bookPath(room), body("a", time.Now().Add(-3*time.Hour).Truncate(time.Minute).In(time.FixedZone("x", 14*3600)).Format(time.RFC3339), rfc(s)), 422, "start_time"},
		{"AC-4.8 seconds start", bookPath(room), body("a", s.Add(30*time.Second).Format(time.RFC3339), rfc(s.Add(time.Hour))), 422, "start_time"},
		{"AC-4.8 seconds end", bookPath(room), body("a", rfc(s), s.Add(time.Hour+5*time.Second).Format(time.RFC3339)), 422, "end_time"},
		{"AC-4.8 subsecond", bookPath(room), body("a", s.Add(500*time.Millisecond).Format("2006-01-02T15:04:05.000Z07:00"), rfc(s.Add(time.Hour))), 422, "start_time"},
		{"AC-4.9 empty booker", bookPath(room), body("", rfc(s), rfc(s.Add(time.Hour))), 422, "booker_name"},
		{"AC-4.9 blank booker", bookPath(room), body("   ", rfc(s), rfc(s.Add(time.Hour))), 422, "booker_name"},
		{"AC-4.9 101 booker", bookPath(room), body(strings.Repeat("b", 101), rfc(s), rfc(s.Add(time.Hour))), 422, "booker_name"},
		{"malformed json", bookPath(room), `{`, 400, ""},
		{"unknown field", bookPath(room), `{"booker_name":"a","start_time":"x","end_time":"y","zzz":1}`, 400, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { do(t, "POST", c.path, c.body).wantProblem(t, c.status, "", c.field) })
	}
	// boundaries accepted: exactly 15m, exactly 4h, off-grid 09:07-09:22 (AC-4.5/4.6/4.8)
	book(t, room, "a", at(d, 1, 0), at(d, 1, 15)).wantStatus(t, 201)
	book(t, room, "a", at(d, 2, 0), at(d, 6, 0)).wantStatus(t, 201)
	book(t, room, "a", at(d, 9, 7), at(d, 9, 22)).wantStatus(t, 201)
	book(t, room, strings.Repeat("b", 100), at(d, 12, 0), at(d, 13, 0)).wantStatus(t, 201)
	// AC-4.7: start == now (minute boundary) is racy by nature; start next minute accepted
	nm := time.Now().UTC().Truncate(time.Minute).Add(time.Minute)
	book(t, room, "a", nm, nm.Add(15*time.Minute)).wantStatus(t, 201)
}

// ---------------------------------------------------------------- US-5 overlap

func TestOverlap_Matrix(t *testing.T) {
	room := newRoom(t)
	room2 := newRoom(t)
	d := futureDay()
	book(t, room, "Owner", at(d, 9, 0), at(d, 10, 0)).wantStatus(t, 201)
	conflicts := [][2]time.Time{
		{at(d, 9, 30), at(d, 10, 30)}, {at(d, 8, 30), at(d, 9, 30)}, {at(d, 9, 15), at(d, 9, 45)},
		{at(d, 8, 0), at(d, 11, 0)}, {at(d, 9, 0), at(d, 10, 0)},
	}
	for i, c := range conflicts { // AC-5.1, AC-5.2, AC-5.9
		r := book(t, room, "Intruder", c[0], c[1])
		r.wantProblem(t, 409, "/problems/booking-conflict", "")
		if strings.Contains(string(r.Raw), "Owner") {
			t.Fatalf("case %d leaks booker name: %s", i, r.Raw)
		}
	}
	book(t, room, "a", at(d, 10, 0), at(d, 11, 0)).wantStatus(t, 201) // AC-5.3
	book(t, room, "a", at(d, 8, 0), at(d, 9, 0)).wantStatus(t, 201)   // AC-5.3
	book(t, room2, "a", at(d, 9, 0), at(d, 10, 0)).wantStatus(t, 201) // AC-5.4
}

func TestOverlap_ConcurrentSameRoom(t *testing.T) { // AC-5.5 / AC-5.9
	room := newRoom(t)
	d := futureDay()
	const n = 40
	var mu sync.Mutex
	got := map[int]int{}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			// mix identical and shifted overlapping ranges, all overlapping 09:30-10:00
			s := at(d, 9, 0).Add(time.Duration(i%4) * 10 * time.Minute)
			r := book(t, room, fmt.Sprintf("u%d", i), s, s.Add(time.Hour))
			mu.Lock()
			got[r.Status]++
			mu.Unlock()
		}(i)
	}
	close(start)
	wg.Wait()
	if got[201] != 1 || got[409] != n-1 || len(got) != 2 {
		t.Fatalf("statuses = %v, want 1x201 %dx409 and nothing else", got, n-1)
	}
	list := do(t, "GET", fmt.Sprintf("/api/v1/rooms/%d/bookings?date=%s&tz=UTC", room, d.Format("2006-01-02")), nil)
	list.wantStatus(t, 200)
	if data := list.JSON["data"].([]any); len(data) != 1 {
		t.Fatalf("active bookings in DB view = %d, want 1", len(data))
	}
}

func TestOverlap_ConcurrentBackToBack(t *testing.T) { // AC-5.6
	room := newRoom(t)
	d := futureDay()
	const n = 24
	var mu sync.Mutex
	got := map[int]int{}
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s := at(d, 0, 0).Add(time.Duration(i) * time.Hour)
			r := book(t, room, "b", s, s.Add(time.Hour))
			mu.Lock()
			got[r.Status]++
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	if got[201] != n || len(got) != 1 {
		t.Fatalf("statuses = %v, want %dx201", got, n)
	}
}

// ---------------------------------------------------------------- US-6 list by date

func TestList_Day(t *testing.T) {
	room := newRoom(t)
	other := newRoom(t)
	d := futureDay()
	ds := d.Format("2006-01-02")
	list := func(q string) resp {
		return do(t, "GET", fmt.Sprintf("/api/v1/rooms/%d/bookings?%s", room, q), nil)
	}
	// UTC day boundaries (tz=UTC)
	book(t, room, "late", at(d, 23, 0).Add(-time.Hour), at(d, 23, 0)).wantStatus(t, 201) // 22:00-23:00
	b2 := book(t, room, "c", at(d, 15, 0), at(d, 16, 0))
	b2.wantStatus(t, 201)
	book(t, room, "early", at(d, 8, 0), at(d, 9, 0)).wantStatus(t, 201)
	book(t, room, "span", at(d, 23, 30), at(d, 24, 30)).wantStatus(t, 201) // spans into next day
	book(t, other, "other", at(d, 8, 0), at(d, 9, 0)).wantStatus(t, 201)   // AC-6.5
	// adjacent previous day ends exactly at 00:00 -> excluded (AC-6.3)
	book(t, room, "prev", at(d, -1, 0), at(d, 0, 0)).wantStatus(t, 201)
	// next day starting exactly 24:00 -> excluded
	room3 := newRoom(t)
	book(t, room3, "next", at(d, 24, 0), at(d, 25, 0)).wantStatus(t, 201)
	if r3 := do(t, "GET", fmt.Sprintf("/api/v1/rooms/%d/bookings?date=%s&tz=UTC", room3, ds), nil); len(r3.JSON["data"].([]any)) != 0 {
		t.Fatalf("booking starting exactly at next-day 00:00 listed: %s", r3.Raw)
	}

	r := list("date=" + ds + "&tz=UTC")
	r.wantStatus(t, 200)
	data := r.JSON["data"].([]any)
	var names []string
	prev := ""
	for _, it := range data {
		m := it.(map[string]any)
		names = append(names, m["booker_name"].(string))
		if s := m["start_time"].(string); s < prev {
			t.Fatalf("not ordered by start: %v", names)
		} else {
			prev = s
		}
	}
	if strings.Join(names, ",") != "early,c,late,span" && strings.Join(names, ",") != "early,c,late,span" {
		// order by start: early 08, c 15, late 22, span 23:30
		t.Fatalf("names = %v, want early,c,late,span (AC-6.1/6.3/6.5)", names)
	}
	if r.JSON["date"] != ds || r.JSON["tz"] != "UTC" || r.JSON["truncated"] != false {
		t.Fatalf("meta: %s", r.Raw)
	}
	// AC-6.2: span visible next day too
	nd := d.AddDate(0, 0, 1).Format("2006-01-02")
	r = list("date=" + nd + "&tz=UTC")
	r.wantStatus(t, 200)
	got := []string{}
	for _, it := range r.JSON["data"].([]any) {
		got = append(got, it.(map[string]any)["booker_name"].(string))
	}
	if strings.Join(got, ",") != "span" {
		t.Fatalf("next day = %v want span", got)
	}
	// AC-6.7: Bangkok (+7): 17:00Z previous day .. 17:00Z. "late" 22:00Z is next day in BKK.
	r = list("date=" + ds + "&tz=Asia/Bangkok")
	r.wantStatus(t, 200)
	got = got[:0]
	for _, it := range r.JSON["data"].([]any) {
		got = append(got, it.(map[string]any)["booker_name"].(string))
	}
	if strings.Join(got, ",") != "prev,early,c" { // prev: 23:00Z-00:00Z of day-1 = 06:00-07:00 BKK on d -> included
		t.Fatalf("bangkok = %v want prev,early,c", got)
	}
	// default tz (omitted) must equal Asia/Bangkok
	rd := list("date=" + ds)
	rd.wantStatus(t, 200)
	if rd.JSON["tz"] != "Asia/Bangkok" || string(mustJSON(rd.JSON["data"])) != string(mustJSON(r.JSON["data"])) {
		t.Fatalf("default tz not Bangkok: %s", rd.Raw)
	}
	// AC-6.4 cancelled excluded by default, included with flag
	id := int64(num(b2.JSON["id"]))
	do(t, "POST", fmt.Sprintf("/api/v1/bookings/%d/cancellation", id), map[string]any{"booker_name": "c"}).wantStatus(t, 200)
	r = list("date=" + ds + "&tz=UTC")
	for _, it := range r.JSON["data"].([]any) {
		if it.(map[string]any)["booker_name"] == "c" {
			t.Fatal("cancelled booking listed by default")
		}
	}
	r = list("date=" + ds + "&tz=UTC&include_cancelled=true")
	found := false
	for _, it := range r.JSON["data"].([]any) {
		if m := it.(map[string]any); m["booker_name"] == "c" {
			found = m["status"] == "cancelled" && m["cancelled_at"] != nil
		}
	}
	if !found {
		t.Fatalf("cancelled not shown with include_cancelled: %s", r.Raw)
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func TestList_Errors(t *testing.T) {
	room := newRoom(t)
	p := func(q string) string { return fmt.Sprintf("/api/v1/rooms/%d/bookings?%s", room, q) }
	for _, q := range []string{"", "date=2026-13-01", "date=01/12/2026", "date=2026-12-1", "date=abc", "date=2030-01-01&tz=Foo/Bar", "date=2030-01-01&tz=Local", "date=2030-01-01&tz=", "date=2030-01-01&include_cancelled=maybe"} {
		do(t, "GET", p(q), nil).wantProblem(t, 422, "", "") // AC-6.6, AC-6.7
	}
	do(t, "GET", "/api/v1/rooms/999999999/bookings?date=2030-01-01", nil).wantProblem(t, 404, "", "") // AC-6.8
	do(t, "GET", "/api/v1/rooms/abc/bookings?date=2030-01-01", nil).wantProblem(t, 400, "", "id")
	r := do(t, "GET", p("date=2030-01-01"), nil) // empty room
	r.wantStatus(t, 200)
	if !strings.Contains(string(r.Raw), `"data":[]`) {
		t.Fatalf("want data [] : %s", r.Raw)
	}
	do(t, "GET", p("date=2001-01-01"), nil).wantStatus(t, 200) // AC-6.9 past date
}

// ---------------------------------------------------------------- US-7 cancel

func cancelPath(id int64) string { return fmt.Sprintf("/api/v1/bookings/%d/cancellation", id) }

func TestCancel(t *testing.T) {
	room := newRoom(t)
	d := futureDay()
	b := book(t, room, "Somchai", at(d, 9, 0), at(d, 10, 0))
	b.wantStatus(t, 201)
	id := int64(num(b.JSON["id"]))

	do(t, "POST", cancelPath(id), map[string]any{"booker_name": "Other"}).wantProblem(t, 403, "/problems/booker-mismatch", "") // AC-7.4
	if g := do(t, "GET", fmt.Sprintf("/api/v1/bookings/%d", id), nil); g.JSON["status"] != "active" {
		t.Fatalf("booking changed after 403: %s", g.Raw)
	}
	do(t, "POST", cancelPath(id), map[string]any{"booker_name": ""}).wantProblem(t, 422, "", "booker_name")
	do(t, "POST", cancelPath(id), `{}`).wantProblem(t, 422, "", "booker_name")
	do(t, "POST", cancelPath(id), `{`).wantProblem(t, 400, "", "")
	do(t, "POST", cancelPath(999999999), map[string]any{"booker_name": "x"}).wantProblem(t, 404, "", "") // AC-7.3
	do(t, "POST", "/api/v1/bookings/abc/cancellation", map[string]any{"booker_name": "x"}).wantProblem(t, 400, "", "id")

	c := do(t, "POST", cancelPath(id), map[string]any{"booker_name": "  sOMCHAI "}) // AC-7.1 case-insens, trimmed
	c.wantStatus(t, 200)
	at1, _ := c.JSON["cancelled_at"].(string)
	if c.JSON["status"] != "cancelled" || at1 == "" {
		t.Fatalf("body %s", c.Raw)
	}
	time.Sleep(20 * time.Millisecond)
	c2 := do(t, "POST", cancelPath(id), map[string]any{"booker_name": "Somchai"}) // AC-7.5 idempotent
	c2.wantStatus(t, 200)
	if c2.JSON["cancelled_at"] != at1 {
		t.Fatalf("cancelled_at overwritten: %v -> %v", at1, c2.JSON["cancelled_at"])
	}
	// AC-5.8 / AC-7.2: slot freed
	book(t, room, "Another", at(d, 9, 0), at(d, 10, 0)).wantStatus(t, 201)
	// record kept (soft cancel)
	do(t, "GET", fmt.Sprintf("/api/v1/bookings/%d", id), nil).wantStatus(t, 200)
}

func TestCancel_InProgress(t *testing.T) { // AC-7.1 in-progress booking can be cancelled (takes up to ~60 s)
	if testing.Short() {
		t.Skip("short")
	}
	room := newRoom(t)
	s := time.Now().UTC().Truncate(time.Minute).Add(time.Minute)
	b := book(t, room, "Live", s, s.Add(15*time.Minute))
	b.wantStatus(t, 201)
	time.Sleep(time.Until(s) + 2*time.Second)
	do(t, "POST", cancelPath(int64(num(b.JSON["id"]))), map[string]any{"booker_name": "Live"}).wantStatus(t, 200)
}

func TestCancel_EndedBookingIs409(t *testing.T) { // AC-7.6 needs a past booking: seeded directly in the DB
	db := pgdb(t)
	room := newRoom(t)
	var id int64
	err := db.QueryRow(`INSERT INTO bookings (room_id, booker_name, start_at, end_at, status, created_at)
		VALUES ($1,'Past', now() - interval '3 hours', now() - interval '2 hours', 'active', now()) RETURNING id`, room).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	do(t, "POST", cancelPath(id), map[string]any{"booker_name": "Past"}).wantProblem(t, 409, "/problems/booking-ended", "")
	do(t, "POST", cancelPath(id), map[string]any{"booker_name": "Nope"}).wantProblem(t, 403, "", "") // 403 before 409
}

func TestCancelRebookRace(t *testing.T) { // AC-7.7
	for round := 0; round < 25; round++ {
		room := newRoom(t)
		d := futureDay()
		b := book(t, room, "A", at(d, 9, 0), at(d, 10, 0))
		b.wantStatus(t, 201)
		id := int64(num(b.JSON["id"]))
		var wg sync.WaitGroup
		var rebook resp
		wg.Add(2)
		go func() {
			defer wg.Done()
			do(t, "POST", cancelPath(id), map[string]any{"booker_name": "A"}).wantStatus(t, 200)
		}()
		go func() { defer wg.Done(); rebook = book(t, room, "B", at(d, 9, 30), at(d, 10, 30)) }()
		wg.Wait()
		if rebook.Status != 201 && rebook.Status != 409 {
			t.Fatalf("rebook status %d: %s", rebook.Status, rebook.Raw)
		}
		l := do(t, "GET", fmt.Sprintf("/api/v1/rooms/%d/bookings?date=%s&tz=UTC", room, d.Format("2006-01-02")), nil)
		active := len(l.JSON["data"].([]any))
		want := 0
		if rebook.Status == 201 {
			want = 1
		}
		if active != want {
			t.Fatalf("round %d: rebook=%d active=%d", round, rebook.Status, active)
		}
	}
}

// ---------------------------------------------------------------- DB invariants

func TestDB_StoredInUTC_NoDuplicateActive(t *testing.T) {
	db := pgdb(t)
	room := newRoom(t)
	d := futureDay()
	book(t, room, "x", at(d, 9, 0), at(d, 10, 0)).wantStatus(t, 201)
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM bookings WHERE room_id=$1 AND status='active'`, room).Scan(&n); err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	var start time.Time
	if err := db.QueryRow(`SELECT start_at FROM bookings WHERE room_id=$1`, room).Scan(&start); err != nil || !start.Equal(at(d, 9, 0)) {
		t.Fatalf("start=%v err=%v", start, err)
	}
}
