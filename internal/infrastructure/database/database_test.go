package database

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newLoggedDB(t *testing.T, buf *bytes.Buffer) *gorm.DB {
	t.Helper()
	lg := NewLogger(slog.New(slog.NewJSONHandler(buf, nil)))
	db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{Logger: lg})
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
	if err := db.Exec("CREATE TABLE people (id INTEGER PRIMARY KEY, name TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	buf.Reset() // Warn level: the CREATE above must not be logged anyway
	return db
}

// M-4: failed statements are logged as JSON through slog, with placeholders
// instead of bound values (no PII in logs).
func TestLogger_ErrorIsJSONAndHasNoBoundValues(t *testing.T) {
	var buf bytes.Buffer
	db := newLoggedDB(t, &buf)

	err := db.Exec("INSERT INTO missing_table (name) VALUES (?)", "secret-alice").Error
	if err == nil {
		t.Fatal("expected an error")
	}
	line := strings.TrimSpace(buf.String())
	if line == "" {
		t.Fatal("failed statement was not logged")
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(line), &rec); err != nil {
		t.Fatalf("log line is not JSON: %q: %v", line, err)
	}
	if rec["level"] != "ERROR" {
		t.Errorf("level = %v, want ERROR", rec["level"])
	}
	if strings.Contains(line, "secret-alice") {
		t.Errorf("bound value leaked into the log: %s", line)
	}
	if !strings.Contains(line, "missing_table") {
		t.Errorf("statement text missing from the log: %s", line)
	}
}

func TestLogger_QuietOnSuccessAndNotFound(t *testing.T) {
	var buf bytes.Buffer
	db := newLoggedDB(t, &buf)
	if err := db.Exec("INSERT INTO people (name) VALUES (?)", "bob").Error; err != nil {
		t.Fatal(err)
	}
	var row struct {
		ID   int64
		Name string
	}
	err := db.Table("people").Where("name = ?", "nobody").Take(&row).Error
	if err != gorm.ErrRecordNotFound {
		t.Fatalf("err = %v, want ErrRecordNotFound", err)
	}
	if buf.Len() != 0 {
		t.Errorf("expected no log output for success / record-not-found, got: %s", buf.String())
	}
}

// F-4: constraint violations the repositories translate into 4xx outcomes
// (duplicate room name -> 409, unknown room -> 404) are expected and must not log
// at ERROR; a real SQL error still does.
func TestLogger_ExpectedConstraintViolationsAreNotErrors(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		wantLevel string // "" = nothing logged
	}{
		{"duplicate key is quiet", gorm.ErrDuplicatedKey, ""},
		{"wrapped duplicate key is quiet", fmt.Errorf("insert: %w", gorm.ErrDuplicatedKey), ""},
		{"foreign key violation is quiet", gorm.ErrForeignKeyViolated, ""},
		{"real error stays ERROR", errors.New("connection reset"), "ERROR"},
		{"check violation stays ERROR", gorm.ErrCheckConstraintViolated, "ERROR"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			lg := NewLogger(slog.New(slog.NewJSONHandler(&buf, nil)))
			lg.Trace(context.Background(), time.Now(), func() (string, int64) { return "INSERT INTO rooms (name) VALUES (?)", 0 }, tc.err)
			if tc.wantLevel == "" {
				if buf.Len() != 0 {
					t.Fatalf("expected no log, got: %s", buf.String())
				}
				return
			}
			var rec map[string]any
			if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &rec); err != nil {
				t.Fatalf("not JSON: %q: %v", buf.String(), err)
			}
			if rec["level"] != tc.wantLevel {
				t.Errorf("level = %v, want %s", rec["level"], tc.wantLevel)
			}
		})
	}
}

// An expected violation that is also slow is still reported as a slow query
// (WARN), and LogMode keeps the filtering.
func TestLogger_ExpectedViolationSlowIsWarnAndLogModeKeepsFilter(t *testing.T) {
	var buf bytes.Buffer
	lg := NewLogger(slog.New(slog.NewJSONHandler(&buf, nil)))
	lg.Trace(context.Background(), time.Now().Add(-time.Second), func() (string, int64) { return "INSERT", 0 }, gorm.ErrDuplicatedKey)
	var rec map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &rec); err != nil || rec["level"] != "WARN" {
		t.Fatalf("slow expected violation: level=%v err=%v out=%s", rec["level"], err, buf.String())
	}

	buf.Reset()
	lg.LogMode(logger.Warn).Trace(context.Background(), time.Now(), func() (string, int64) { return "INSERT", 0 }, gorm.ErrDuplicatedKey)
	if buf.Len() != 0 {
		t.Errorf("LogMode dropped the filter: %s", buf.String())
	}
}

func TestLogger_SlowQueryIsWarn(t *testing.T) {
	var buf bytes.Buffer
	lg := NewLogger(slog.New(slog.NewJSONHandler(&buf, nil)))
	begin := time.Now().Add(-time.Second)
	lg.Trace(context.Background(), begin, func() (string, int64) { return "SELECT 1 WHERE a = ?", 1 }, nil)
	var rec map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &rec); err != nil {
		t.Fatalf("not JSON: %q: %v", buf.String(), err)
	}
	if rec["level"] != "WARN" {
		t.Errorf("level = %v, want WARN for a slow query", rec["level"])
	}

	buf.Reset()
	lg.Trace(context.Background(), time.Now(), func() (string, int64) { return "SELECT 1", 1 }, nil)
	if buf.Len() != 0 {
		t.Errorf("fast query must not be logged at Warn level: %s", buf.String())
	}
}

func TestOpenReadiness_UnsupportedDriver(t *testing.T) {
	if _, err := OpenReadiness(Config{Driver: "oracle", DSN: "x"}); err == nil {
		t.Fatal("want an error for an unsupported driver")
	}
}
