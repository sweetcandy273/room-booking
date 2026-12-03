package http

import (
	"context"
	"strconv"

	"github.com/gofiber/fiber/v2"

	"example.com/roombooking/internal/domain"
	"example.com/roombooking/internal/usecase/booking"
)

// BookingUseCase is the input port the booking handler needs (consumer side).
type BookingUseCase interface {
	Create(ctx context.Context, in booking.CreateInput) (domain.Booking, error)
	Get(ctx context.Context, id int64) (domain.Booking, error)
	List(ctx context.Context, in booking.ListInput) (booking.ListOutput, error)
	Cancel(ctx context.Context, id int64, bookerName string) (domain.Booking, error)
}

// BookingHandler adapts HTTP to the booking use cases.
type BookingHandler struct {
	uc BookingUseCase
}

// NewBookingHandler creates the handler.
func NewBookingHandler(uc BookingUseCase) *BookingHandler { return &BookingHandler{uc: uc} }

// Register mounts the booking routes under r (e.g. the /api/v1 group):
// /rooms/:id/bookings (POST, GET) and /bookings/:id (GET, POST .../cancellation).
func (h *BookingHandler) Register(r fiber.Router) {
	r.Post("/rooms/:id/bookings", h.create)
	r.Get("/rooms/:id/bookings", h.listForRoom)
	r.Get("/bookings/:id", h.get)
	r.Post("/bookings/:id/cancellation", h.cancel)
}

// POST /rooms/:id/bookings -> 201 + Location | 400 | 404 | 409 | 413 | 422 | 503
func (h *BookingHandler) create(c *fiber.Ctx) error {
	roomID, err := ParseID(c)
	if err != nil {
		return err
	}
	var req createBookingRequest
	if err := DecodeJSON(c, &req); err != nil {
		return err
	}
	b, err := h.uc.Create(c.UserContext(), booking.CreateInput{
		RoomID: roomID, BookerName: req.BookerName, StartTime: req.StartTime, EndTime: req.EndTime,
	})
	if err != nil {
		return err
	}
	c.Location("/api/v1/bookings/" + strconv.FormatInt(b.ID, 10))
	return c.Status(fiber.StatusCreated).JSON(toBookingResponse(b))
}

// GET /rooms/:id/bookings?date=&tz=&include_cancelled= -> 200 | 400 | 404 | 422
func (h *BookingHandler) listForRoom(c *fiber.Ctx) error {
	roomID, err := ParseID(c)
	if err != nil {
		return err
	}
	v := &domain.ValidationError{}
	in := booking.ListInput{
		RoomID:           roomID,
		IncludeCancelled: QueryBool(c, v, "include_cancelled", false),
	}
	in.Date, _ = QueryString(c, "date")
	if tz, ok := QueryString(c, "tz"); ok {
		in.TZ = &tz
	}
	if err := v.OrNil(); err != nil {
		return err
	}
	out, err := h.uc.List(c.UserContext(), in)
	if err != nil {
		return err
	}
	resp := bookingListResponse{
		Data:      make([]bookingResponse, len(out.Bookings)),
		Date:      out.Date,
		TZ:        out.TZ,
		Truncated: out.Truncated,
	}
	for i, b := range out.Bookings {
		resp.Data[i] = toBookingResponse(b)
	}
	return c.JSON(resp)
}

// GET /bookings/:id -> 200 | 400 | 404
func (h *BookingHandler) get(c *fiber.Ctx) error {
	id, err := ParseID(c)
	if err != nil {
		return err
	}
	b, err := h.uc.Get(c.UserContext(), id)
	if err != nil {
		return err
	}
	return c.JSON(toBookingResponse(b))
}

// POST /bookings/:id/cancellation -> 200 | 400 | 403 | 404 | 409 | 413 | 422
func (h *BookingHandler) cancel(c *fiber.Ctx) error {
	id, err := ParseID(c)
	if err != nil {
		return err
	}
	var req cancelBookingRequest
	if err := DecodeJSON(c, &req); err != nil {
		return err
	}
	b, err := h.uc.Cancel(c.UserContext(), id, req.BookerName)
	if err != nil {
		return err
	}
	return c.JSON(toBookingResponse(b))
}
