package domain

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func intp(i int) *int { return &i }

func fieldsOf(t *testing.T, err error) map[string]string {
	t.Helper()
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("want *ValidationError, got %T (%v)", err, err)
	}
	m := map[string]string{}
	for _, f := range ve.Fields {
		m[f.Field] = f.Message
	}
	return m
}

func TestNewRoom(t *testing.T) {
	now := time.Date(2026, 11, 21, 3, 4, 5, 0, time.UTC)
	tests := []struct {
		name       string
		inName     string
		capacity   *int
		wantName   string
		wantKey    string
		wantFields []string // empty = valid
	}{
		{"valid", "Alpha", intp(10), "Alpha", "alpha", nil},                              // AC-1.2 base
		{"trimmed", "  Alpha  ", intp(10), "Alpha", "alpha", nil},                        // AC-1.2
		{"name key lowercased for dup check", " ALPHA ", intp(1), "ALPHA", "alpha", nil}, // AC-1.6
		{"name 100 runes ok", strings.Repeat("ก", 100), intp(5), strings.Repeat("ก", 100), strings.Repeat("ก", 100), nil},
		{"name 101 runes", strings.Repeat("ก", 101), intp(5), "", "", []string{"name"}}, // AC-1.3
		{"name empty", "", intp(5), "", "", []string{"name"}},
		{"name blank", "   \t", intp(5), "", "", []string{"name"}},
		{"capacity 1 ok", "A", intp(1), "A", "a", nil},
		{"capacity 1000 ok", "A", intp(1000), "A", "a", nil},
		{"capacity 0", "A", intp(0), "", "", []string{"capacity"}}, // AC-1.4
		{"capacity -5", "A", intp(-5), "", "", []string{"capacity"}},
		{"capacity 1001", "A", intp(1001), "", "", []string{"capacity"}},
		{"capacity missing", "A", nil, "", "", []string{"capacity"}}, // AC-1.5
		{"all errors at once", "", nil, "", "", []string{"name", "capacity"}},
		// L-1: control characters and invisible formatting characters are refused.
		{"name with NUL", "Al\x00pha", intp(5), "", "", []string{"name"}},
		{"name with inner tab", "Al\tpha", intp(5), "", "", []string{"name"}},
		{"name with newline", "Alpha\nBeta", intp(5), "", "", []string{"name"}},
		{"name with DEL", "Al\x7fpha", intp(5), "", "", []string{"name"}},
		{"name with C1 control", "Al\u0085pha", intp(5), "", "", []string{"name"}},
		{"name with zero-width space", "Al\u200bpha", intp(5), "", "", []string{"name"}},
		{"name with leading zero-width space", "\u200bAlpha", intp(5), "", "", []string{"name"}},
		{"name with bidi override", "Al\u202epha", intp(5), "", "", []string{"name"}},
		{"name with bidi isolate", "\u2066Alpha\u2069", intp(5), "", "", []string{"name"}},
		{"name with soft hyphen", "Al\u00adpha", intp(5), "", "", []string{"name"}},
		{"name with BOM", "\ufeffAlpha", intp(5), "", "", []string{"name"}},
		{"thai with combining marks ok", "ห้องประชุมใหญ่ ชั้น 2", intp(5), "ห้องประชุมใหญ่ ชั้น 2", "ห้องประชุมใหญ่ ชั้น 2", nil},
		{"accented ok", "Café", intp(5), "Café", "café", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, err := NewRoom(tc.inName, tc.capacity, now)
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
				if !errors.Is(err, ErrInvalidInput) {
					t.Error("errors.Is(err, ErrInvalidInput) = false")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if r.Name != tc.wantName || r.NameKey != tc.wantKey || r.Capacity != *tc.capacity || !r.CreatedAt.Equal(now) {
				t.Errorf("room = %+v", r)
			}
		})
	}
}

func TestDomainErrorsClassification(t *testing.T) {
	tests := []struct {
		err  error
		is   error
		isNo error
	}{
		{ErrRoomNotFound, ErrNotFound, ErrConflict},
		{ErrBookingNotFound, ErrNotFound, ErrConflict},
		{ErrRoomNameTaken, ErrConflict, ErrNotFound},
		{ErrBookingOverlap, ErrConflict, ErrNotFound},
		{ErrBookingEnded, ErrConflict, ErrNotFound},
	}
	for _, tc := range tests {
		if !errors.Is(tc.err, tc.is) || errors.Is(tc.err, tc.isNo) {
			t.Errorf("%v: wrong classification", tc.err)
		}
	}
	if errors.Is(ErrBookerMismatch, ErrConflict) || errors.Is(ErrBusy, ErrConflict) {
		t.Error("ErrBookerMismatch/ErrBusy must be standalone")
	}
	if errors.Is(ErrRoomNameTaken, ErrBookingOverlap) {
		t.Error("room-name conflict must be distinguishable from booking overlap (AC-5.9)")
	}
}
