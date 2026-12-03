package testutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBudget_QueryBudget(t *testing.T) {
	b, err := LoadBudget("testdata/budget_ok.yaml")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, key, dialect, category string
		want                         int
		wantErr                      bool
	}{
		{name: "int override", key: "GET /api/v1/rooms", dialect: "postgres", category: "list", want: 2},
		{name: "int override applies to any dialect", key: "GET /api/v1/rooms", dialect: "mysql", category: "list", want: 2},
		{name: "per-dialect postgres", key: "POST /api/v1/rooms/{id}/bookings", dialect: "postgres", category: "create", want: 4},
		{name: "per-dialect mysql", key: "POST /api/v1/rooms/{id}/bookings", dialect: "mysql", category: "create", want: 5},
		{name: "missing dialect errors", key: "POST /api/v1/rooms/{id}/bookings", dialect: "sqlite", category: "create", wantErr: true},
		{name: "missing key uses category", key: "GET /api/v1/rooms/{id}", dialect: "postgres", category: "get", want: 1},
		{name: "missing key uses update category", key: "POST /x", dialect: "postgres", category: "update", want: 3},
		{name: "empty category uses default", key: "GET /unknown", dialect: "postgres", category: "", want: 3},
		{name: "unknown category errors", key: "GET /unknown", dialect: "postgres", category: "nope", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := b.QueryBudgetFor(tc.key, tc.dialect, tc.category)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("got %d, want %d", got, tc.want)
			}
		})
	}
}

func TestBudget_QueryBudgetDefaultCategory(t *testing.T) {
	b, err := LoadBudget("testdata/budget_ok.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := b.QueryBudget("GET /unknown", "postgres"); err != nil || got != 3 {
		t.Fatalf("got %d, %v; want 3, nil", got, err)
	}
	if got, err := b.QueryBudget("GET /api/v1/rooms", "mysql"); err != nil || got != 2 {
		t.Fatalf("got %d, %v; want 2, nil", got, err)
	}
}

func TestLoadBudget_Errors(t *testing.T) {
	for _, p := range []string{"testdata/budget_bad.yaml", "testdata/budget_badtype.yaml", "testdata/missing.yaml"} {
		if _, err := LoadBudget(p); err == nil {
			t.Errorf("LoadBudget(%s): want error", p)
		}
	}
}

func TestFindModuleRoot(t *testing.T) {
	root, err := FindModuleRoot("testdata")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("go.mod not in %s: %v", root, err)
	}
	if _, err := FindModuleRoot(t.TempDir()); err == nil {
		t.Fatal("want error outside a module")
	}
}

func TestLoadProjectBudget(t *testing.T) {
	b, err := LoadProjectBudget()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.QueryBudget("anything", "postgres"); err != nil {
		t.Fatal(err)
	}
}
