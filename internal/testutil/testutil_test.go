package testutil

import "testing"

// TestCheckGoroutineLeak_DetectsLeak proves the detector fails on a real leak.
func TestCheckGoroutineLeak_DetectsLeak(t *testing.T) {
	ft := &recordingTB{TB: t}
	CheckGoroutineLeak(ft)
	block := make(chan struct{})
	go func() { <-block }() // leaked on purpose
	for _, c := range ft.cleanups {
		c()
	}
	close(block)
	if !ft.failed {
		t.Fatal("leak not detected")
	}
}

type recordingTB struct {
	testing.TB
	failed   bool
	cleanups []func()
}

func (r *recordingTB) Helper()               {}
func (r *recordingTB) Errorf(string, ...any) { r.failed = true }
func (r *recordingTB) Cleanup(fn func())     { r.cleanups = append(r.cleanups, fn) }
