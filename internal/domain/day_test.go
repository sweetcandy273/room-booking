package domain

import (
	"testing"
	"time"
)

func TestDayRange(t *testing.T) {
	bkk, err := time.LoadLocation("Asia/Bangkok")
	if err != nil {
		t.Skipf("tzdata unavailable: %v", err)
	}
	ny, _ := time.LoadLocation("America/New_York")
	utc := func(y int, mo time.Month, d, h int) time.Time { return time.Date(y, mo, d, h, 0, 0, 0, time.UTC) }
	tests := []struct {
		name     string
		date     string
		loc      *time.Location
		from, to time.Time
		invalid  bool
	}{
		{"bangkok", "2026-12-01", bkk, utc(2026, 11, 30, 17), utc(2026, 12, 1, 17), false}, // AC-6.7
		{"utc", "2026-12-01", time.UTC, utc(2026, 12, 1, 0), utc(2026, 12, 2, 0), false},
		{"nil loc is utc", "2026-12-01", nil, utc(2026, 12, 1, 0), utc(2026, 12, 2, 0), false},
		{"dst spring forward is 23h", "2026-03-08", ny, utc(2026, 3, 8, 5), utc(2026, 3, 9, 4), false},
		{"dst fall back is 25h", "2026-11-01", ny, utc(2026, 11, 1, 4), utc(2026, 11, 2, 5), false},
		{"month rollover", "2026-12-31", time.UTC, utc(2026, 12, 31, 0), utc(2027, 1, 1, 0), false},
		{"leap day", "2028-02-29", time.UTC, utc(2028, 2, 29, 0), utc(2028, 3, 1, 0), false},
		{"month 13", "2026-13-01", time.UTC, time.Time{}, time.Time{}, true}, // AC-6.6
		{"dd/mm/yyyy", "01/12/2026", time.UTC, time.Time{}, time.Time{}, true},
		{"empty", "", time.UTC, time.Time{}, time.Time{}, true},
		{"no zero padding", "2026-1-1", time.UTC, time.Time{}, time.Time{}, true},
		{"with time part", "2026-12-01T00:00:00Z", time.UTC, time.Time{}, time.Time{}, true},
		{"feb 30", "2026-02-30", time.UTC, time.Time{}, time.Time{}, true},
		{"last allowed year", "9998-12-31", time.UTC, utc(9998, 12, 31, 0), utc(9999, 1, 1, 0), false},
		{"year 9999 would push the range past MaxYear", "9999-06-01", time.UTC, time.Time{}, time.Time{}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			from, to, err := DayRange(tc.date, tc.loc)
			if tc.invalid {
				if got := fieldsOf(t, err); got["date"] == "" {
					t.Errorf("want error on field date, got %v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !from.Equal(tc.from) || !to.Equal(tc.to) || from.Location() != time.UTC || to.Location() != time.UTC {
				t.Errorf("range = [%v, %v), want [%v, %v) in UTC", from, to, tc.from, tc.to)
			}
		})
	}
}

// AC-6.2/6.3/6.7 semantics: a booking spanning midnight is in both days, a
// booking touching the boundary is in neither neighbour, and 17:30Z is 12-02 in Bangkok.
func TestDayRange_BookingMembership(t *testing.T) {
	bkk, err := time.LoadLocation("Asia/Bangkok")
	if err != nil {
		t.Skipf("tzdata unavailable: %v", err)
	}
	in := func(date string, b Booking) bool {
		from, to, err := DayRange(date, bkk)
		if err != nil {
			t.Fatal(err)
		}
		return b.Overlaps(from, to)
	}
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	span := Booking{Start: at("2026-12-01T23:30:00+07:00"), End: at("2026-12-02T00:30:00+07:00")}
	if !in("2026-12-01", span) || !in("2026-12-02", span) {
		t.Error("midnight-spanning booking must be in both days (AC-6.2)")
	}
	endsAtMidnight := Booking{Start: at("2026-11-30T23:00:00+07:00"), End: at("2026-12-01T00:00:00+07:00")}
	if in("2026-12-01", endsAtMidnight) {
		t.Error("booking ending exactly at 00:00 must not be in that day (AC-6.3)")
	}
	startsAtNext := Booking{Start: at("2026-12-02T00:00:00+07:00"), End: at("2026-12-02T01:00:00+07:00")}
	if in("2026-12-01", startsAtNext) {
		t.Error("booking starting exactly at next 00:00 must not be in the day (AC-6.3)")
	}
	late := Booking{Start: at("2026-12-01T17:30:00Z"), End: at("2026-12-01T18:30:00Z")}
	if in("2026-12-01", late) || !in("2026-12-02", late) {
		t.Error("17:30Z is 12-02 in Bangkok (AC-6.7)")
	}
}
