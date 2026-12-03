//go:build integration

package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm/logger"

	"example.com/roombooking/internal/infrastructure/config"
	"example.com/roombooking/internal/infrastructure/database"
	"example.com/roombooking/internal/testutil"
)

// sqlRecorder captures every statement GORM sends (BEGIN/COMMIT are not GORM statements).
type sqlRecorder struct {
	logger.Interface
	mu   sync.Mutex
	sqls []string
}

func (r *sqlRecorder) LogMode(logger.LogLevel) logger.Interface { return r }
func (r *sqlRecorder) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	s, _ := fc()
	r.mu.Lock()
	r.sqls = append(r.sqls, s)
	r.mu.Unlock()
}
func (r *sqlRecorder) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.sqls
	r.sqls = nil
	return out
}

// TestQA_SQLPerRequest measures counted SQL statements of every endpoint on a real
// PostgreSQL through the whole stack (handler -> use case -> repo) and checks them
// against resource-budget.yaml. Run with -v to see the statements.
func TestQA_SQLPerRequest(t *testing.T) {
	dsn := os.Getenv("TEST_PG_DSN")
	if dsn == "" {
		t.Skip("TEST_PG_DSN not set")
	}
	rec := &sqlRecorder{Interface: logger.Discard}
	db, err := database.Open(database.Config{Driver: database.DriverPostgres, DSN: dsn, MaxOpenConns: 10, MaxIdleConns: 10, Logger: rec})
	if err != nil {
		t.Fatal(err)
	}
	dir := "../../migrations/postgres"
	testutil.ApplyDownMigrations(t, db, dir)
	testutil.ApplyMigrations(t, db, dir)
	qc := testutil.CountQueries(t, db)
	// Baseline taken after the DB pools exist so long-lived pool/driver goroutines are not counted
	// as per-request leaks (PrepareStmt is off, so there is no statement-cache janitor).
	testutil.CheckGoroutineLeak(t)
	readyDB, err := database.OpenReadiness(database.Config{Driver: database.DriverPostgres, DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	loc, _ := time.LoadLocation("Asia/Bangkok")
	app := buildApp(slog.New(slog.NewTextHandler(io.Discard, nil)), db, readyDB, config.Config{DefaultTZ: loc})
	t.Cleanup(func() {
		_ = app.Shutdown()
		_ = readyDB.Close()
		if s, err := db.DB(); err == nil {
			_ = s.Close()
		}
	})

	day := time.Now().UTC().AddDate(0, 0, 30).Truncate(24 * time.Hour)
	st := day.Add(9 * time.Hour).Format(time.RFC3339)
	en := day.Add(10 * time.Hour).Format(time.RFC3339)
	bk := fmt.Sprintf(`{"booker_name":"qa","start_time":"%s","end_time":"%s"}`, st, en)

	call := func(method, path, body string) int {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := app.Test(req, -1)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	// seed
	call("POST", "/api/v1/rooms", `{"name":"R1","capacity":5}`)
	for i := 0; i < 25; i++ {
		call("POST", "/api/v1/rooms", fmt.Sprintf(`{"name":"seed-%02d","capacity":5}`, i))
	}
	rec.take()

	// Every budget comes from resource-budget.yaml for the active dialect. Endpoints without an
	// override use the category noted here: create -> create, list/get -> get, bookings of a
	// room by date -> list, cancellation -> update. Rows with no SQL (422, /readyz) stay 0.
	dialect := database.DriverPostgres
	budgets, err := testutil.LoadProjectBudget()
	if err != nil {
		t.Fatal(err)
	}
	budgetFor := func(key, category string) int64 {
		n, err := budgets.QueryBudgetFor(key, dialect, category)
		if err != nil {
			t.Fatalf("budget for %q: %v", key, err)
		}
		return int64(n)
	}
	const (
		kRoomCreate = "POST /api/v1/rooms"
		kRoomList   = "GET /api/v1/rooms"
		kRoomGet    = "GET /api/v1/rooms/{id}"
		kBookCreate = "POST /api/v1/rooms/{id}/bookings"
		kBookByDate = "GET /api/v1/rooms/{id}/bookings"
		kBookGet    = "GET /api/v1/bookings/{id}"
		kBookCancel = "POST /api/v1/bookings/{id}/cancellation"
	)
	bookingBudget := budgetFor(kBookCreate, "create")

	type row struct {
		name, method, path, body string
		want                     int
		budget                   int64
	}
	rows := []row{
		{"POST /rooms (create)", "POST", "/api/v1/rooms", `{"name":"Budget","capacity":4}`, 201, budgetFor(kRoomCreate, "create")},
		{"POST /rooms (409 duplicate)", "POST", "/api/v1/rooms", `{"name":"budget","capacity":4}`, 409, budgetFor(kRoomCreate, "create")},
		{"POST /rooms (422 invalid)", "POST", "/api/v1/rooms", `{"name":"","capacity":4}`, 422, 0},
		{"GET /rooms (list)", "GET", "/api/v1/rooms?page=1&page_size=20", "", 200, budgetFor(kRoomList, "list")},
		{"GET /rooms/{id}", "GET", "/api/v1/rooms/1", "", 200, budgetFor(kRoomGet, "get")},
		{"GET /rooms/{id} 404", "GET", "/api/v1/rooms/9999", "", 404, budgetFor(kRoomGet, "get")},
		{"POST /rooms/{id}/bookings (201)", "POST", "/api/v1/rooms/1/bookings", bk, 201, bookingBudget},
		{"POST /rooms/{id}/bookings (409)", "POST", "/api/v1/rooms/1/bookings", bk, 409, bookingBudget},
		{"POST /rooms/{id}/bookings (404)", "POST", "/api/v1/rooms/9999/bookings", bk, 404, bookingBudget},
		{"POST /rooms/{id}/bookings (422)", "POST", "/api/v1/rooms/1/bookings", `{"booker_name":"","start_time":"x","end_time":"y"}`, 422, 0},
		{"GET /rooms/{id}/bookings?date", "GET", "/api/v1/rooms/1/bookings?date=" + day.Format("2006-01-02") + "&tz=UTC", "", 200, budgetFor(kBookByDate, "list")},
		{"GET /bookings/{id}", "GET", "/api/v1/bookings/1", "", 200, budgetFor(kBookGet, "get")},
		{"POST /bookings/{id}/cancellation (200)", "POST", "/api/v1/bookings/1/cancellation", `{"booker_name":"qa"}`, 200, budgetFor(kBookCancel, "update")},
		{"POST /bookings/{id}/cancellation (repeat)", "POST", "/api/v1/bookings/1/cancellation", `{"booker_name":"qa"}`, 200, budgetFor(kBookCancel, "update")},
		{"GET /readyz", "GET", "/readyz", "", 204, 0},
	}
	for _, r := range rows {
		rec.take()
		qc.Reset()
		got := call(r.method, r.path, r.body)
		sqls := rec.take()
		n := qc.Count()
		verdict := "OK"
		if got != r.want {
			t.Errorf("%s: status %d, want %d", r.name, got, r.want)
		}
		if n > r.budget {
			verdict = "OVER"
			t.Errorf("%s: %d statements, budget %d", r.name, n, r.budget)
		}
		t.Logf("SQLCOUNT | %-45s | status %d | statements %d / budget %d | %s", r.name, got, n, r.budget, verdict)
		for _, s := range sqls {
			t.Logf("    SQL: %s", s)
			up := strings.ToUpper(s)
			if strings.Contains(up, "SELECT *") || strings.Contains(up, "SELECT \"") && strings.Contains(up, ".*") {
				t.Errorf("%s: SELECT * detected: %s", r.name, s)
			}
		}
	}
}
