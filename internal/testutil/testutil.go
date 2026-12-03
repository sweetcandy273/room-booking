// Package testutil provides helpers for resource-aware tests:
// counting SQL statements per operation and detecting goroutine leaks.
package testutil

import (
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
)

// QueryCounter counts SQL statements executed through a *gorm.DB.
type QueryCounter struct {
	n atomic.Int64
}

// Count returns the number of statements since the last Reset.
func (c *QueryCounter) Count() int64 { return c.n.Load() }

// Reset sets the counter to zero.
func (c *QueryCounter) Reset() { c.n.Store(0) }

// CountQueries registers GORM callbacks that count every statement
// (create, query, update, delete, row, raw). Call once per *gorm.DB.
func CountQueries(tb testing.TB, db *gorm.DB) *QueryCounter {
	tb.Helper()
	c := &QueryCounter{}
	inc := func(*gorm.DB) { c.n.Add(1) }
	const name = "testutil:count_queries"
	cb := db.Callback()
	register := []error{
		cb.Create().After("gorm:create").Register(name, inc),
		cb.Query().After("gorm:query").Register(name, inc),
		cb.Update().After("gorm:update").Register(name, inc),
		cb.Delete().After("gorm:delete").Register(name, inc),
		cb.Row().After("gorm:row").Register(name, inc),
		cb.Raw().After("gorm:raw").Register(name, inc),
	}
	for _, err := range register {
		if err != nil {
			tb.Fatalf("register query counter: %v", err)
		}
	}
	return c
}

// AssertMaxQueries fails if more than max statements ran during fn.
func AssertMaxQueries(tb testing.TB, c *QueryCounter, max int64, fn func()) {
	tb.Helper()
	c.Reset()
	fn()
	if got := c.Count(); got > max {
		tb.Errorf("ran %d SQL statements, budget is %d (possible N+1 or redundant query)", got, max)
	}
}

// knownLongLived are background goroutines started once per process by libraries.
// They are not leaks. Add entries only with a comment explaining why.
var knownLongLived = []string{
	"fasthttp.updateServerDate",           // Fiber/fasthttp: refreshes the Date header once per second
	"fasthttp.(*workerPool).Start.func2",  // fasthttp: idle-worker cleaner; Stop() closes its channel but it exits only after its 10 s sleep
	"database/sql.(*DB).connectionOpener", // closed when the *sql.DB is closed (check Close is called)
}

// interestingGoroutines returns the number of goroutines that are not in knownLongLived.
func interestingGoroutines() (int, string) {
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	n := 0
	var kept []string
	for _, g := range strings.Split(string(buf), "\n\n") {
		if g == "" {
			continue
		}
		skip := false
		for _, k := range knownLongLived {
			if strings.Contains(g, k) {
				skip = true
				break
			}
		}
		if !skip {
			n++
			kept = append(kept, g)
		}
	}
	return n, strings.Join(kept, "\n\n")
}

// CheckGoroutineLeak records the goroutine count now and, at test cleanup,
// fails if it has not returned to that level within 2 seconds.
// Known library background goroutines (knownLongLived) are ignored.
func CheckGoroutineLeak(tb testing.TB) {
	tb.Helper()
	before, _ := interestingGoroutines()
	tb.Cleanup(func() {
		deadline := time.Now().Add(2 * time.Second)
		for {
			now, stacks := interestingGoroutines()
			if now <= before {
				return
			}
			if time.Now().After(deadline) {
				tb.Errorf("goroutine leak: before=%d after=%d\n%s", before, now, stacks)
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
}
