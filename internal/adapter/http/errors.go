// Package http is the HTTP adapter: Fiber handlers, DTOs and RFC 9457 errors.
package http

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/gofiber/fiber/v2"

	"example.com/roombooking/internal/domain"
)

// Problem is an RFC 9457 problem details response (application/problem+json).
type Problem struct {
	Type   string         `json:"type"`
	Title  string         `json:"title"`
	Status int            `json:"status"`
	Detail string         `json:"detail,omitempty"`
	Errors []ProblemField `json:"errors,omitempty"`
}

// ProblemField is one invalid field.
type ProblemField struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

const (
	problemContentType = "application/problem+json"
	aboutBlank         = "about:blank"

	typeRoomNameTaken   = "/problems/room-name-taken"
	typeBookingConflict = "/problems/booking-conflict"
	typeBookingEnded    = "/problems/booking-ended"
	typeBookerMismatch  = "/problems/booker-mismatch"
	typeBusy            = "/problems/busy"
)

// badRequestError is a 400 raised by the adapter itself (bad path id, malformed JSON).
type badRequestError struct {
	detail string
	fields []ProblemField
}

func (e *badRequestError) Error() string { return "bad request: " + e.detail }

// newBadRequest builds a 400 error with an optional per-field list.
func newBadRequest(detail string, fields ...ProblemField) error {
	return &badRequestError{detail: detail, fields: fields}
}

func writeProblem(c *fiber.Ctx, status int, typ, title, detail string, fields []ProblemField) error {
	return c.Status(status).JSON(Problem{
		Type:   typ,
		Title:  title,
		Status: status,
		Detail: detail,
		Errors: fields,
	}, problemContentType)
}

// writeBusy is the 503 "retry" response shared by lock timeout, deadline and cancellation.
func writeBusy(c *fiber.Ctx) error {
	c.Set(fiber.HeaderRetryAfter, "1")
	return writeProblem(c, http.StatusServiceUnavailable, typeBusy, "Service busy, retry", "", nil)
}

// ErrorHandler maps domain errors to HTTP. It is the ONLY place that knows the
// mapping, and it never exposes internal error text for 5xx. Specific errors are
// checked before generic ones.
func ErrorHandler(log *slog.Logger) fiber.ErrorHandler {
	return func(c *fiber.Ctx, err error) error {
		var ve *domain.ValidationError
		var br *badRequestError
		var fe *fiber.Error
		attrs := []any{
			"request_id", c.GetRespHeader(fiber.HeaderXRequestID),
			"method", c.Method(),
			"path", c.Path(),
		}
		switch {
		case errors.As(err, &br):
			return writeProblem(c, http.StatusBadRequest, aboutBlank, "Bad Request", br.detail, br.fields)
		case errors.As(err, &ve):
			fields := make([]ProblemField, len(ve.Fields))
			for i, f := range ve.Fields {
				fields[i] = ProblemField{Field: f.Field, Message: f.Message}
			}
			return writeProblem(c, http.StatusUnprocessableEntity, aboutBlank, "Validation failed", "", fields)
		case errors.Is(err, domain.ErrRoomNotFound):
			return writeProblem(c, http.StatusNotFound, aboutBlank, "Not Found", "room not found", nil)
		case errors.Is(err, domain.ErrBookingNotFound):
			return writeProblem(c, http.StatusNotFound, aboutBlank, "Not Found", "booking not found", nil)
		case errors.Is(err, domain.ErrNotFound):
			return writeProblem(c, http.StatusNotFound, aboutBlank, "Not Found", "resource not found", nil)
		case errors.Is(err, domain.ErrRoomNameTaken):
			return writeProblem(c, http.StatusConflict, typeRoomNameTaken, "Room name already exists", "", nil)
		case errors.Is(err, domain.ErrBookingOverlap):
			// Expected business outcome: info level, no booker names or booking ids (AC-5.9).
			log.InfoContext(c.UserContext(), "booking conflict", attrs...)
			return writeProblem(c, http.StatusConflict, typeBookingConflict, "Booking conflict",
				"the requested time overlaps an existing active booking in this room", nil)
		case errors.Is(err, domain.ErrBookingEnded):
			return writeProblem(c, http.StatusConflict, typeBookingEnded, "Booking already ended", "", nil)
		case errors.Is(err, domain.ErrConflict):
			return writeProblem(c, http.StatusConflict, aboutBlank, "Conflict", "", nil)
		case errors.Is(err, domain.ErrBookerMismatch):
			return writeProblem(c, http.StatusForbidden, typeBookerMismatch, "Booker name does not match", "", nil)
		case errors.Is(err, domain.ErrBusy):
			// Lock timeout / retries exhausted: "try again", never a 500.
			log.WarnContext(c.UserContext(), "storage busy", attrs...)
			return writeBusy(c)
		case errors.Is(err, context.DeadlineExceeded):
			// The request deadline (RequestTimeout) fired, e.g. inside a database call.
			log.WarnContext(c.UserContext(), "request deadline exceeded", attrs...)
			return writeBusy(c)
		case errors.Is(err, context.Canceled):
			// The client went away or the server is shutting down: not a server fault.
			log.WarnContext(c.UserContext(), "request canceled", attrs...)
			return writeBusy(c)
		case errors.As(err, &fe) && fe.Code < http.StatusInternalServerError:
			// routing errors (404/405), body too large (413), other client errors.
			return writeProblem(c, fe.Code, aboutBlank, http.StatusText(fe.Code), fe.Message, nil)
		default:
			log.ErrorContext(c.UserContext(), "unhandled error", append(attrs, "err", err)...)
			return writeProblem(c, http.StatusInternalServerError, aboutBlank, "Internal Server Error", "", nil)
		}
	}
}
