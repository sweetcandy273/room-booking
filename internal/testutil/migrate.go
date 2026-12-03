package testutil

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"gorm.io/gorm"
)

// ApplyMigrations runs every *.up.sql file in dir (in name order) against db,
// so integration tests exercise the real schema (CHECKs, collations, indexes).
// Statements are split on a ";" at the end of a line; "--" comment lines are
// ignored. It is not a general SQL parser: do not put ";" at a line end inside
// a string literal or a procedure body.
func ApplyMigrations(tb testing.TB, db *gorm.DB, dir string) {
	tb.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.up.sql"))
	if err != nil {
		tb.Fatalf("glob migrations: %v", err)
	}
	if len(files) == 0 {
		tb.Fatalf("no *.up.sql files in %s", dir)
	}
	sort.Strings(files)
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			tb.Fatalf("read %s: %v", f, err)
		}
		for _, stmt := range splitStatements(string(raw)) {
			if err := db.Exec(stmt).Error; err != nil {
				tb.Fatalf("apply %s: %v\nstatement: %s", filepath.Base(f), err, stmt)
			}
		}
	}
}

// ApplyDownMigrations runs every *.down.sql file in dir in reverse name order.
func ApplyDownMigrations(tb testing.TB, db *gorm.DB, dir string) {
	tb.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.down.sql"))
	if err != nil {
		tb.Fatalf("glob migrations: %v", err)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(files)))
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			tb.Fatalf("read %s: %v", f, err)
		}
		for _, stmt := range splitStatements(string(raw)) {
			if err := db.Exec(stmt).Error; err != nil {
				tb.Fatalf("apply %s: %v\nstatement: %s", filepath.Base(f), err, stmt)
			}
		}
	}
}

func splitStatements(sql string) []string {
	var out []string
	var cur strings.Builder
	for _, line := range strings.Split(sql, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		cur.WriteString(line)
		cur.WriteByte('\n')
		if strings.HasSuffix(trimmed, ";") {
			out = append(out, strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(cur.String()), ";")))
			cur.Reset()
		}
	}
	if rest := strings.TrimSpace(cur.String()); rest != "" {
		out = append(out, rest)
	}
	return out
}
