package domain

import (
	"testing"
	"time"
)

var benchNow = time.Date(2026, 11, 21, 3, 0, 0, 0, time.UTC)

func BenchmarkNewBooking(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := NewBooking(1, "Somchai", "2026-12-01T09:00:00+07:00", "2026-12-01T10:00:00+07:00", benchNow); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkNewRoom(b *testing.B) {
	c := 10
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := NewRoom("  Alpha  ", &c, benchNow); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDayRange(b *testing.B) {
	loc, _ := time.LoadLocation("Asia/Bangkok")
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, _, err := DayRange("2026-12-01", loc); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkOverlaps(b *testing.B) {
	bk := Booking{Start: benchNow, End: benchNow.Add(time.Hour)}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = bk.Overlaps(benchNow.Add(30*time.Minute), benchNow.Add(90*time.Minute))
	}
}
