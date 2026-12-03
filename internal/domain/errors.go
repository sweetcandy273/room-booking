// Package domain holds enterprise business rules: entities, value objects and
// domain errors. It must not import any framework (Fiber, GORM, database drivers).
package domain

import (
	"errors"
	"fmt"
	"strings"
)

// Sentinel errors. Outer layers translate them (e.g. to HTTP status codes);
// they never leak storage or transport details.
var (
	ErrNotFound     = errors.New("not found")
	ErrConflict     = errors.New("conflict")
	ErrInvalidInput = errors.New("invalid input")

	ErrRoomNotFound    = fmt.Errorf("room %w", ErrNotFound)
	ErrBookingNotFound = fmt.Errorf("booking %w", ErrNotFound)
	ErrRoomNameTaken   = fmt.Errorf("room name taken: %w", ErrConflict)
	ErrBookingOverlap  = fmt.Errorf("booking overlap: %w", ErrConflict)
	ErrBookingEnded    = fmt.Errorf("booking ended: %w", ErrConflict)

	// ErrBookerMismatch is returned when the caller is not the booker (maps to 403).
	ErrBookerMismatch = errors.New("booker mismatch")
	// ErrBusy is returned when storage stays contended (lock timeout, retries exhausted; maps to 503).
	ErrBusy = errors.New("storage busy")
)

// FieldError describes one invalid field.
type FieldError struct {
	Field   string
	Message string
}

// ValidationError groups field errors. errors.Is(err, ErrInvalidInput) is true.
type ValidationError struct {
	Fields []FieldError
}

func (e *ValidationError) Error() string {
	parts := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		parts = append(parts, fmt.Sprintf("%s: %s", f.Field, f.Message))
	}
	return "invalid input: " + strings.Join(parts, "; ")
}

// Is makes errors.Is(err, ErrInvalidInput) work for *ValidationError.
func (e *ValidationError) Is(target error) bool { return target == ErrInvalidInput }

// Add records a field error.
func (e *ValidationError) Add(field, msg string) { e.Fields = append(e.Fields, FieldError{field, msg}) }

// OrNil returns nil when no field errors were recorded.
func (e *ValidationError) OrNil() error {
	if len(e.Fields) == 0 {
		return nil
	}
	return e
}
