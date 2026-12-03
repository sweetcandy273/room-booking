package http

import (
	"context"
	"strconv"

	"github.com/gofiber/fiber/v2"

	"example.com/roombooking/internal/domain"
	"example.com/roombooking/internal/usecase/room"
)

// RoomUseCase is the input port the room handler needs (consumer side).
type RoomUseCase interface {
	Create(ctx context.Context, in room.CreateInput) (domain.Room, error)
	Get(ctx context.Context, id int64) (domain.Room, error)
	List(ctx context.Context, in room.ListInput) (room.ListOutput, error)
}

// RoomHandler adapts HTTP to the room use cases.
type RoomHandler struct {
	uc RoomUseCase
}

// NewRoomHandler creates the handler.
func NewRoomHandler(uc RoomUseCase) *RoomHandler { return &RoomHandler{uc: uc} }

// Register mounts the room routes under r (e.g. the /api/v1 group).
func (h *RoomHandler) Register(r fiber.Router) {
	g := r.Group("/rooms")
	g.Post("/", h.create)
	g.Get("/", h.list)
	g.Get("/:id", h.get)
}

// POST /rooms -> 201 + Location | 400 | 409 | 413 | 422
func (h *RoomHandler) create(c *fiber.Ctx) error {
	var req createRoomRequest
	if err := DecodeJSON(c, &req); err != nil {
		return err
	}
	r, err := h.uc.Create(c.UserContext(), room.CreateInput{Name: req.Name, Capacity: req.Capacity})
	if err != nil {
		return err
	}
	c.Location("/api/v1/rooms/" + strconv.FormatInt(r.ID, 10))
	return c.Status(fiber.StatusCreated).JSON(toRoomResponse(r))
}

// GET /rooms/:id -> 200 | 400 | 404
func (h *RoomHandler) get(c *fiber.Ctx) error {
	id, err := ParseID(c)
	if err != nil {
		return err
	}
	r, err := h.uc.Get(c.UserContext(), id)
	if err != nil {
		return err
	}
	return c.JSON(toRoomResponse(r))
}

// GET /rooms?page=&page_size= -> 200 | 422
func (h *RoomHandler) list(c *fiber.Ctx) error {
	v := &domain.ValidationError{}
	in := room.ListInput{
		Page:     optionalInt(c, v, "page", room.DefaultPage, 1, room.MaxPage),
		PageSize: optionalInt(c, v, "page_size", room.DefaultPageSize, 1, room.MaxPageSize),
	}
	if err := v.OrNil(); err != nil {
		return err
	}
	out, err := h.uc.List(c.UserContext(), in)
	if err != nil {
		return err
	}
	resp := ListResponse[roomResponse]{
		Data: make([]roomResponse, len(out.Items)), // never null in JSON
		Page: PageInfo{Page: out.Page, PageSize: out.PageSize, Total: out.Total},
	}
	for i, it := range out.Items {
		resp.Data[i] = toRoomResponse(it)
	}
	return c.JSON(resp)
}

// optionalInt returns nil when the query param is absent, else the validated value.
func optionalInt(c *fiber.Ctx, v *domain.ValidationError, name string, def, lo, hi int) *int {
	if _, ok := QueryString(c, name); !ok {
		return nil
	}
	n := QueryInt(c, v, name, def, lo, hi)
	return &n
}
