package domain

import (
	"errors"
	"testing"
	"time"
)

var testNow = time.Date(2026, 11, 21, 3, 0, 0, 0, time.UTC)

func TestNewBooking(t *testing.T) {
	const s = "2026-12-01T09:00:00+07:00" // 02:00Z
	tests := []struct {
		name       string
		booker     string
		start, end string
		now        time.Time
		wantFields []string
		wantStart  time.Time
	}{
		{"valid 60m, offset normalized to UTC", "Somchai", s, "2026-12-01T10:00:00+07:00", testNow, nil, time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)}, // AC-4.1, 4.10
		{"same instant Z", "S", "2026-12-01T02:00:00Z", "2026-12-01T03:00:00Z", testNow, nil, time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)},            // AC-4.10
		{"no offset", "S", "2026-12-01T09:00:00", "2026-12-01T10:00:00", testNow, []string{"start_time", "end_time"}, time.Time{}},                     // AC-4.3
		{"not rfc3339", "S", "tomorrow", "2026-12-01T10:00:00Z", testNow, []string{"start_time"}, time.Time{}},
		{"missing times", "S", "", "", testNow, []string{"start_time", "end_time"}, time.Time{}},
		{"end == start", "S", s, s, testNow, []string{"end_time"}, time.Time{}},                                                                                                   // AC-4.4
		{"end < start", "S", "2026-12-01T10:00:00Z", "2026-12-01T09:00:00Z", testNow, []string{"end_time"}, time.Time{}},                                                          // AC-4.4
		{"14m", "S", "2026-12-01T09:00:00Z", "2026-12-01T09:14:00Z", testNow, []string{"end_time"}, time.Time{}},                                                                  // AC-4.5
		{"15m ok", "S", "2026-12-01T09:07:00Z", "2026-12-01T09:22:00Z", testNow, nil, time.Date(2026, 12, 1, 9, 7, 0, 0, time.UTC)},                                               // AC-4.5, 4.8 (off-grid ok)
		{"4h ok", "S", "2026-12-01T09:00:00Z", "2026-12-01T13:00:00Z", testNow, nil, time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)},                                                // AC-4.6
		{"4h01m", "S", "2026-12-01T09:00:00Z", "2026-12-01T13:01:00Z", testNow, []string{"end_time"}, time.Time{}},                                                                // AC-4.6
		{"seconds on start", "S", "2026-12-01T09:00:30Z", "2026-12-01T10:00:00Z", testNow, []string{"start_time"}, time.Time{}},                                                   // AC-4.8
		{"fraction on end", "S", "2026-12-01T09:00:00Z", "2026-12-01T10:00:00.5Z", testNow, []string{"end_time"}, time.Time{}},                                                    // AC-4.8
		{"start == now ok", "S", "2026-12-01T09:00:00Z", "2026-12-01T10:00:00Z", time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), nil, time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}, // AC-4.7
		{"start == now-1ns", "S", "2026-12-01T09:00:00Z", "2026-12-01T10:00:00Z", time.Date(2026, 12, 1, 9, 0, 0, 1, time.UTC), []string{"start_time"}, time.Time{}},              // AC-4.7
		{"past compared as instant across offsets", "S", "2026-12-01T09:00:00+07:00", "2026-12-01T10:00:00+07:00", time.Date(2026, 12, 1, 2, 1, 0, 0, time.UTC), []string{"start_time"}, time.Time{}},
		{"booker empty", "  ", s, "2026-12-01T10:00:00+07:00", testNow, []string{"booker_name"}, time.Time{}},                 // AC-4.9
		{"booker 101 runes", repeat("ก", 101), s, "2026-12-01T10:00:00+07:00", testNow, []string{"booker_name"}, time.Time{}}, // AC-4.9
		{"booker 100 runes ok", repeat("ก", 100), s, "2026-12-01T10:00:00+07:00", testNow, nil, time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)},
		{"all errors at once", "", "x", "y", testNow, []string{"booker_name", "start_time", "end_time"}, time.Time{}},
		// L-1
		{"booker with NUL", "So\x00m", s, "2026-12-01T10:00:00+07:00", testNow, []string{"booker_name"}, time.Time{}},
		{"booker with newline", "So\nm", s, "2026-12-01T10:00:00+07:00", testNow, []string{"booker_name"}, time.Time{}},
		{"booker with zero-width space", "So\u200bm", s, "2026-12-01T10:00:00+07:00", testNow, []string{"booker_name"}, time.Time{}},
		{"booker with bidi override", "\u202eSom", s, "2026-12-01T10:00:00+07:00", testNow, []string{"booker_name"}, time.Time{}},
		// L-2: instants after UTC year 9998 are refused (storage and formatting limits).
		{"year 9998 ok", "S", "9998-12-31T00:00:00Z", "9998-12-31T01:00:00Z", testNow, nil, time.Date(9998, 12, 31, 0, 0, 0, 0, time.UTC)},
		{"start in year 9999", "S", "9999-01-01T00:00:00Z", "9999-01-01T01:00:00Z", testNow, []string{"start_time", "end_time"}, time.Time{}},
		{"end crosses into year 9999", "S", "9998-12-31T22:00:00Z", "9999-01-01T00:00:00Z", testNow, []string{"end_time"}, time.Time{}},
		{"year 9999 only after UTC conversion", "S", "9998-12-31T23:00:00-05:00", "9998-12-31T23:30:00-05:00", testNow, []string{"start_time", "end_time"}, time.Time{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b, err := NewBooking(9, tc.booker, tc.start, tc.end, tc.now)
			if len(tc.wantFields) > 0 {
				got := fieldsOf(t, err)
				if len(got) != len(tc.wantFields) {
					t.Fatalf("fields = %v, want %v", got, tc.wantFields)
				}
				for _, f := range tc.wantFields {
					if _, ok := got[f]; !ok {
						t.Errorf("missing field error %q in %v", f, got)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !b.Start.Equal(tc.wantStart) || b.Start.Location() != time.UTC || b.End.Location() != time.UTC {
				t.Errorf("start = %v (%v), want UTC %v", b.Start, b.Start.Location(), tc.wantStart)
			}
			if b.Status != BookingActive || b.RoomID != 9 || !b.CreatedAt.Equal(tc.now) || b.CancelledAt != nil {
				t.Errorf("booking = %+v", b)
			}
		})
	}
}

func TestNewBooking_TrimsBookerName(t *testing.T) {
	b, err := NewBooking(1, "  Somchai ", "2026-12-01T09:00:00Z", "2026-12-01T10:00:00Z", testNow)
	if err != nil || b.BookerName != "Somchai" {
		t.Fatalf("got %+v, %v", b, err)
	}
}

func repeat(s string, n int) string {
	out := ""
	for i := 0; i < n; i++ {
		out += s
	}
	return out
}

func TestBooking_Overlaps(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 12, 1, h, m, 0, 0, time.UTC) }
	existing := Booking{Start: at(9, 0), End: at(10, 0)}
	tests := []struct {
		name       string
		start, end time.Time
		want       bool
	}{
		{"partial end overlap 09:30-10:30", at(9, 30), at(10, 30), true},    // AC-5.1
		{"partial start overlap 08:30-09:30", at(8, 30), at(9, 30), true},   // AC-5.2
		{"inside 09:15-09:45", at(9, 15), at(9, 45), true},                  // AC-5.2
		{"enclosing 08:00-11:00", at(8, 0), at(11, 0), true},                // AC-5.2
		{"identical", at(9, 0), at(10, 0), true},                            // AC-5.2
		{"starts at existing end 10:00-11:00", at(10, 0), at(11, 0), false}, // AC-5.3
		{"ends at existing start 08:00-09:00", at(8, 0), at(9, 0), false},   // AC-5.3
		{"far before", at(6, 0), at(7, 0), false},
		{"far after", at(12, 0), at(13, 0), false},
		{"one minute overlap at end", at(9, 59), at(10, 30), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := existing.Overlaps(tc.start, tc.end); got != tc.want {
				t.Errorf("Overlaps = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBooking_CanBeCancelledBy(t *testing.T) {
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	cancelledAt := start.Add(-time.Hour)
	active := Booking{BookerName: "Somchai", Start: start, End: end, Status: BookingActive}
	cancelled := Booking{BookerName: "Somchai", Start: start, End: end, Status: BookingCancelled, CancelledAt: &cancelledAt}
	tests := []struct {
		name string
		b    Booking
		who  string
		now  time.Time
		want error
	}{
		{"future, same name", active, "Somchai", start.Add(-time.Hour), nil},               // AC-7.1
		{"case-insensitive and trimmed", active, "  sOMCHAI ", start.Add(-time.Hour), nil}, // AC-7.1
		{"in progress is cancellable", active, "Somchai", start.Add(30 * time.Minute), nil},
		{"at start instant", active, "Somchai", start, nil},
		{"one ns before end", active, "Somchai", end.Add(-1), nil},
		{"now == end is ended", active, "Somchai", end, ErrBookingEnded},          // AC-7.6
		{"after end", active, "Somchai", end.Add(time.Hour), ErrBookingEnded},     // AC-7.6
		{"wrong name", active, "Other", start.Add(-time.Hour), ErrBookerMismatch}, // AC-7.4
		{"wrong name beats ended", active, "Other", end.Add(time.Hour), ErrBookerMismatch},
		{"already cancelled is idempotent", cancelled, "Somchai", start.Add(-time.Hour), nil}, // AC-7.5
		{"cancelled and ended still ok", cancelled, "Somchai", end.Add(time.Hour), nil},
		{"cancelled, wrong name", cancelled, "Other", start, ErrBookerMismatch},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.b.CanBeCancelledBy(tc.who, tc.now); !errors.Is(got, tc.want) {
				t.Errorf("err = %v, want %v", got, tc.want)
			}
		})
	}
}
