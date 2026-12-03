package main

import (
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"example.com/roombooking/internal/adapter/repository/gormrepo"
	"example.com/roombooking/internal/infrastructure/config"
)

// Whole-stack benchmarks (Fiber app.Test -> handler -> use case -> GORM on in-memory
// SQLite). They measure the framework/mapping cost, not database latency.
func benchApp(b *testing.B) func(method, path, body string) int {
	b.Helper()
	db, err := gorm.Open(sqlite.Open("file:bench?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Discard, TranslateError: true})
	if err != nil {
		b.Fatal(err)
	}
	sqlDB, _ := db.DB()
	sqlDB.SetMaxOpenConns(1)
	b.Cleanup(func() { _ = sqlDB.Close() })
	if err := gormrepo.AutoMigrateForTests(db); err != nil {
		b.Fatal(err)
	}
	app := buildApp(slog.New(slog.NewTextHandler(io.Discard, nil)), db, sqlDB, config.Config{DefaultTZ: time.UTC})
	return func(method, path, body string) int {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := app.Test(req, -1)
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
}

func BenchmarkHTTP_GetRoom(b *testing.B) {
	call := benchApp(b)
	call("POST", "/api/v1/rooms", `{"name":"Alpha","capacity":8}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if s := call("GET", "/api/v1/rooms/1", ""); s != 200 {
			b.Fatal(s)
		}
	}
}

func BenchmarkHTTP_CreateBooking(b *testing.B) {
	call := benchApp(b)
	call("POST", "/api/v1/rooms", `{"name":"Alpha","capacity":8}`)
	base := time.Now().UTC().AddDate(0, 0, 5).Truncate(time.Hour)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s := base.Add(time.Duration(i) * time.Hour) // distinct slot per op: always 201
		body := fmt.Sprintf(`{"booker_name":"qa","start_time":"%s","end_time":"%s"}`, s.Format(time.RFC3339), s.Add(time.Hour).Format(time.RFC3339))
		if st := call("POST", "/api/v1/rooms/1/bookings", body); st != 201 {
			b.Fatal(st)
		}
	}
}

func BenchmarkHTTP_ListDay(b *testing.B) {
	call := benchApp(b)
	call("POST", "/api/v1/rooms", `{"name":"Alpha","capacity":8}`)
	base := time.Now().UTC().AddDate(0, 0, 5).Truncate(24 * time.Hour)
	for i := 0; i < 20; i++ {
		s := base.Add(time.Duration(i) * time.Hour)
		call("POST", "/api/v1/rooms/1/bookings", fmt.Sprintf(`{"booker_name":"qa","start_time":"%s","end_time":"%s"}`, s.Format(time.RFC3339), s.Add(time.Hour).Format(time.RFC3339)))
	}
	path := "/api/v1/rooms/1/bookings?date=" + base.Format("2006-01-02") + "&tz=UTC"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if s := call("GET", path, ""); s != 200 {
			b.Fatal(s)
		}
	}
}
