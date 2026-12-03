package testutil

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Budget is the SQL part of resource-budget.yaml.
type Budget struct {
	categories map[string]int
	overrides  map[string]any // value: int or map[dialect]int
}

// budgetCategories are the plain-int keys of sql.max_queries_per_request.
var budgetCategories = []string{"default", "list", "get", "create", "update"}

// LoadBudget parses sql.max_queries_per_request from a resource-budget.yaml file.
func LoadBudget(path string) (*Budget, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw struct {
		SQL struct {
			Max map[string]any `yaml:"max_queries_per_request"`
		} `yaml:"sql"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	b := &Budget{categories: map[string]int{}, overrides: map[string]any{}}
	for _, c := range budgetCategories {
		v, ok := raw.SQL.Max[c]
		if !ok {
			continue
		}
		n, ok := v.(int)
		if !ok {
			return nil, fmt.Errorf("%s: %s must be an int, got %T", path, c, v)
		}
		b.categories[c] = n
	}
	rawOver, _ := raw.SQL.Max["overrides"].(map[string]any)
	for key, v := range rawOver {
		switch t := v.(type) {
		case int:
			b.overrides[key] = t
		case map[string]any:
			per := map[string]int{}
			for d, dv := range t {
				n, ok := dv.(int)
				if !ok {
					return nil, fmt.Errorf("%s: override %q dialect %q must be an int, got %T", path, key, d, dv)
				}
				per[d] = n
			}
			b.overrides[key] = per
		default:
			return nil, fmt.Errorf("%s: override %q must be an int or a per-dialect map, got %T", path, key, v)
		}
	}
	return b, nil
}

// QueryBudget returns the budget for endpointKey ("METHOD /path") on dialect, falling
// back to the "default" category when there is no override.
func (b *Budget) QueryBudget(endpointKey, dialect string) (int, error) {
	return b.QueryBudgetFor(endpointKey, dialect, "default")
}

// QueryBudgetFor is QueryBudget with an explicit fallback category (default, list, get,
// create, update; "" means default). An override wins over the category; a per-dialect
// override without the requested dialect is an error, never a silent fallback.
func (b *Budget) QueryBudgetFor(endpointKey, dialect, category string) (int, error) {
	switch o := b.overrides[endpointKey].(type) {
	case int:
		return o, nil
	case map[string]int:
		n, ok := o[dialect]
		if !ok {
			return 0, fmt.Errorf("budget override %q has no value for dialect %q", endpointKey, dialect)
		}
		return n, nil
	}
	if category == "" {
		category = "default"
	}
	n, ok := b.categories[category]
	if !ok {
		return 0, fmt.Errorf("budget category %q not defined", category)
	}
	return n, nil
}

// FindModuleRoot walks up from start until a directory containing go.mod is found.
func FindModuleRoot(start string) (string, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found above %s", start)
		}
		dir = parent
	}
}

// LoadProjectBudget loads resource-budget.yaml from the module root of the working directory.
func LoadProjectBudget() (*Budget, error) {
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	root, err := FindModuleRoot(wd)
	if err != nil {
		return nil, err
	}
	return LoadBudget(filepath.Join(root, "resource-budget.yaml"))
}
