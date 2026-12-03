package booking

import (
	"fmt"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // zones must resolve without OS tzdata
)

func TestLoadZone(t *testing.T) {
	tests := []struct {
		name   string
		in     string
		wantOK bool
	}{
		{"valid", "Asia/Bangkok", true},
		{"utc", "UTC", true},
		{"empty", "", false},
		{"Local is refused", "Local", false},
		{"unknown", "Foo/Bar", false},
		{"64 chars max (unknown name still refused)", strings.Repeat("a", 64), false},
		{"over 64 chars refused before any lookup", "America/" + strings.Repeat("a", 60), false},
		{"path traversal", "../etc/passwd", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			loc, ok := loadZone(tc.in)
			if ok != tc.wantOK || (ok && loc == nil) {
				t.Errorf("loadZone(%q) = %v, %v; want ok=%v", tc.in, loc, ok, tc.wantOK)
			}
		})
	}
}

// L-8: valid zones are loaded once and then served from memory.
func TestLoadZone_IsCached(t *testing.T) {
	// Reset the process-wide cache: TestLoadZone_CacheIsBounded leaves it full, which
	// made this test fail on every run after the first with -count>1 (QA finding).
	zoneCache.Range(func(k, _ any) bool { zoneCache.Delete(k); return true })
	zoneCacheSize.Store(0)
	a, ok := loadZone("Europe/Paris")
	if !ok {
		t.Fatal("Europe/Paris must load")
	}
	b, _ := loadZone("Europe/Paris")
	if a != b {
		t.Errorf("second lookup returned a different *time.Location; want the cached one")
	}
}

// L-8: the cache stops growing at maxCachedZones, so attacker-chosen (valid but
// case-variant) names cannot exhaust memory.
func TestLoadZone_CacheIsBounded(t *testing.T) {
	zoneCache.Range(func(k, _ any) bool { zoneCache.Delete(k); return true })
	zoneCacheSize.Store(0)
	for i := 0; i < maxCachedZones+50; i++ {
		storeZone(fmt.Sprintf("zone-%d", i), time.UTC)
	}
	if n := zoneCacheSize.Load(); n != maxCachedZones {
		t.Errorf("cache size = %d, want exactly %d", n, maxCachedZones)
	}
}
