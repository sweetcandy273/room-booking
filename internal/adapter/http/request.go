package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/gofiber/fiber/v2"

	"example.com/roombooking/internal/domain"
)

// DecodeJSON is strict: unknown fields, wrong types, malformed JSON and trailing
// data are rejected with a 400 problem (via ErrorHandler).
// encoding/json copies strings, so values stay valid after the handler returns.
//
// It reads c.BodyRaw(), not c.Body(): in Fiber v2 Body() transparently inflates
// Content-Encoding (gzip, br, ...) with no limit after decoding, which is a
// decompression bomb. The server also rejects such requests with 415 earlier
// (RejectContentEncoding); this keeps DecodeJSON safe on its own.
func DecodeJSON(c *fiber.Ctx, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(c.BodyRaw()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return newBadRequest("invalid JSON body: " + jsonErrorText(err))
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return newBadRequest("invalid JSON body: unexpected data after object")
	}
	return nil
}

func jsonErrorText(err error) string {
	var syn *json.SyntaxError
	var typ *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syn):
		return fmt.Sprintf("syntax error at offset %d", syn.Offset)
	case errors.As(err, &typ):
		return fmt.Sprintf("field %q must be %s", typ.Field, typ.Type)
	case errors.Is(err, io.EOF):
		return "body is empty"
	default:
		return "malformed or unexpected content"
	}
}

// ParseID converts the "id" path param to a positive int64, else a 400 problem
// (AC-2.3). The raw string from c.Params is backed by a reused buffer, so it is
// converted immediately and never retained.
func ParseID(c *fiber.Ctx) (int64, error) {
	id, err := strconv.ParseInt(c.Params("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, newBadRequest("id must be a positive integer",
			ProblemField{Field: "id", Message: "must be a positive integer"})
	}
	return id, nil
}

// QueryInt reads an optional integer query param in [min, max]. When absent it
// returns def. An invalid value records a field error on v and returns def.
func QueryInt(c *fiber.Ctx, v *domain.ValidationError, name string, def, min, max int) int {
	raw, ok := QueryString(c, name)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < min || n > max {
		v.Add(name, fmt.Sprintf("must be an integer between %d and %d", min, max))
		return def
	}
	return n
}

// QueryBool reads an optional "true"/"false" query param. Anything else records
// a field error on v and returns def.
func QueryBool(c *fiber.Ctx, v *domain.ValidationError, name string, def bool) bool {
	raw, ok := QueryString(c, name)
	if !ok {
		return def
	}
	switch raw {
	case "true":
		return true
	case "false":
		return false
	}
	v.Add(name, `must be "true" or "false"`)
	return def
}

// QueryString returns the query param value and whether it was present at all
// (so an explicit empty "tz=" can be told apart from an absent one). The value
// is copied because fiber's strings are backed by reused buffers.
func QueryString(c *fiber.Ctx, name string) (string, bool) {
	if !c.Context().QueryArgs().Has(name) {
		return "", false
	}
	return string(c.Context().QueryArgs().Peek(name)), true
}

// ListResponse is the paginated list envelope: data is never null.
type ListResponse[T any] struct {
	Data []T      `json:"data"`
	Page PageInfo `json:"page"`
}

// PageInfo is the pagination block of ListResponse.
type PageInfo struct {
	Page     int   `json:"page"`
	PageSize int   `json:"page_size"`
	Total    int64 `json:"total"`
}
