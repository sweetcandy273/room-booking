package main

import (
	"context"
	"database/sql"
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
	"example.com/roombooking/internal/testutil"
)

// TestBuildApp_Wiring checks that the real handlers, use cases and repositories
// are connected (SQLite, sequential; concurrency is covered by the integration test).
func TestBuildApp_Wiring(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:wiring?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Discard, TranslateError: true})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := sqlDB.Close(); err != nil {
			t.Errorf("close db: %v", err)
		}
	})
	if err := gormrepo.AutoMigrateForTests(db); err != nil {
		t.Fatal(err)
	}
	app := buildApp(slog.New(slog.NewTextHandler(io.Discard, nil)), db, sqlDB, config.Config{DefaultTZ: time.UTC})

	tests := []struct {
		name, method, path, body string
		want                     int
	}{
		{"readyz pings the db", "GET", "/readyz", "", 204},
		{"web UI index", "GET", "/", "", 200},
		{"unknown non-API path is 404", "GET", "/nope", "", 404},
		{"create room", "POST", "/api/v1/rooms", `{"name":"Alpha","capacity":8}`, 201},
		{"get room", "GET", "/api/v1/rooms/1", "", 200},
		{"list rooms", "GET", "/api/v1/rooms", "", 200},
		{"book unknown room", "POST", "/api/v1/rooms/99/bookings", `{"booker_name":"a","start_time":"2999-01-01T09:00:00Z","end_time":"2999-01-01T10:00:00Z"}`, 404},
		{"day list", "GET", "/api/v1/rooms/1/bookings?date=2999-01-01&tz=Asia/Bangkok", "", 200},
		{"booking not found", "GET", "/api/v1/bookings/5", "", 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			if tt.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			resp, err := app.Test(req, -1)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != tt.want {
				b, _ := io.ReadAll(resp.Body)
				t.Fatalf("status = %d, want %d: %s", resp.StatusCode, tt.want, b)
			}
		})
	}
}

// M-2: /readyz uses its own pool, so it still answers while every connection of
// the main pool is taken by (slow or lock-waiting) requests.
func TestBuildApp_ReadyzNotStarvedByMainPool(t *testing.T) {
	testutil.CheckGoroutineLeak(t)
	const dsn = "file:readiness?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	mainDB, _ := db.DB()
	mainDB.SetMaxOpenConns(1)
	readyDB, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatal(err)
	}
	readyDB.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := readyDB.Close(); err != nil {
			t.Errorf("close ready db: %v", err)
		}
		if err := mainDB.Close(); err != nil {
			t.Errorf("close main db: %v", err)
		}
	})
	app := buildApp(slog.New(slog.NewTextHandler(io.Discard, nil)), db, readyDB, config.Config{DefaultTZ: time.UTC})

	held, err := mainDB.Conn(context.Background()) // exhaust the main pool
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := mainDB.PingContext(ctx); err == nil {
		t.Fatal("precondition failed: main pool should be exhausted")
	}

	resp, err := app.Test(httptest.NewRequest("GET", "/readyz", nil), -1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 204 {
		t.Errorf("/readyz = %d while the main pool is exhausted, want 204", resp.StatusCode)
	}
}
