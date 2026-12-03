package testutil

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestSplitStatements(t *testing.T) {
	in := "-- header; with semicolon\nCREATE TABLE a (\n  id INT,\n  x INT -- c\n);\n\nCREATE INDEX i ON a (id);\nSELECT 1"
	want := []string{"CREATE TABLE a (\n  id INT,\n  x INT -- c\n)", "CREATE INDEX i ON a (id)", "SELECT 1"}
	if got := splitStatements(in); !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestApplyMigrations_SQLite(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("0002_more.up.sql", "ALTER TABLE t ADD COLUMN y INT;\n")
	write("0001_init.up.sql", "-- init\nCREATE TABLE t (id INTEGER PRIMARY KEY, x INT);\nCREATE INDEX idx_t_x ON t (x);\n")
	write("0001_init.down.sql", "DROP TABLE IF EXISTS t;\n")

	db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{})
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

	ApplyMigrations(t, db, dir) // 0002 sorts after 0001, so ALTER works
	if err := db.Exec("INSERT INTO t (id, x, y) VALUES (1, 2, 3)").Error; err != nil {
		t.Fatalf("schema not applied: %v", err)
	}
	ApplyDownMigrations(t, db, dir)
	if db.Exec("INSERT INTO t (id) VALUES (2)").Error == nil {
		t.Error("table still exists after down migration")
	}
}

// The real migrations must split into the expected statements (2 tables + 1 index,
// or 2 tables for MySQL where the index is inline) and the down files into 2 drops.
func TestSplitStatements_RealMigrations(t *testing.T) {
	tests := []struct {
		file string
		want int
	}{
		{"../../migrations/postgres/0001_init.up.sql", 3},
		{"../../migrations/mysql/0001_init.up.sql", 2},
		{"../../migrations/postgres/0001_init.down.sql", 2},
		{"../../migrations/mysql/0001_init.down.sql", 2},
	}
	for _, tc := range tests {
		raw, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatal(err)
		}
		if got := splitStatements(string(raw)); len(got) != tc.want {
			t.Errorf("%s: %d statements, want %d: %q", tc.file, len(got), tc.want, got)
		}
	}
}
