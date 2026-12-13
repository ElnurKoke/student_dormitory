package bookings

import (
	"errors"
	"net/http"
	"strconv"
	"student_dormitory/internal/modules/auth"
	"student_dormitory/internal/modules/inventory"
	"student_dormitory/internal/platform/httpserver"
)

type ActorSource interface {
	ActorID(*http.Request) (string, error)
	CSRFToken(*http.Request) (string, error)
}
type Handler struct {
	s *Service
	a ActorSource
	r *httpserver.Renderer
}

func NewHandler(s *Service, a ActorSource, r *httpserver.Renderer) *Handler { return &Handler{s, a, r} }

type page struct {
	Bookings                   []Booking
	Places                     []inventory.BookingPlace
	Workspace                  Workspace
	ApplicationID, RoomID, Key string
	Staff, Select, Detail      bool
}

func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	status := 500
	switch {
	case errors.Is(err, auth.ErrUnauthenticated):
		status = 401
	case errors.Is(err, auth.ErrForbidden):
		status = 403
	case errors.Is(err, ErrNotFound):
		status = 404
	case errors.Is(err, ErrRight):
		h.r.Render(w, r, 403, "error", httpserver.Page{Title: "Нет права на бронирование", Status: 403, Message: "Нужно действующее одобрение комиссии на текущий учебный год."})
		return
	case errors.Is(err, ErrValidation):
		h.r.Render(w, r, 422, "error", httpserver.Page{Title: "Проверьте данные", Status: 422, Message: "Укажите основание до 1000 символов и повторите действие из актуальной формы."})
		return
	case errors.Is(err, ErrConflict), errors.Is(err, inventory.ErrConflict):
		actor, actorErr := h.a.ActorID(r)
		app := r.PostForm.Get("application_id")
		room := r.PostForm.Get("room_id")
		if actorErr == nil && app != "" {
			if ps, readErr := h.s.Places(r.Context(), actor, app, room); readErr == nil {
				token, _ := h.a.CSRFToken(r)
				h.r.Render(w, r, 409, "bookings", httpserver.Page{Title: "Конфликт бронирования", Status: 409, Message: "Место или бронь уже изменены. Обновите доступность и выберите свободное место.", CSRFToken: token, Data: page{Select: true, Places: ps, ApplicationID: app, RoomID: room, Key: NewKey()}})
				return
			}
		}
		h.r.Render(w, r, 409, "booking_conflict", httpserver.Page{Title: "Конфликт бронирования", Status: 409, Data: r.PostForm.Get("application_id")})
		return
	}
	h.r.Error(w, r, status)
}
func (h *Handler) render(w http.ResponseWriter, r *http.Request, v page) {
	token, err := h.a.CSRFToken(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.r.Render(w, r, 200, "bookings", httpserver.Page{Title: "Бронирование", CSRFToken: token, Data: v})
}
func (h *Handler) List(staff bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, err := h.a.ActorID(r)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		list, err := h.s.List(r.Context(), actor, staff)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		h.render(w, r, page{Bookings: list, Staff: staff})
	})
}
func (h *Handler) Select(w http.ResponseWriter, r *http.Request) {
	actor, err := h.a.ActorID(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	app := r.URL.Query().Get("application_id")
	room := r.URL.Query().Get("room_id")
	ps, err := h.s.Places(r.Context(), actor, app, room)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, r, page{Select: true, Places: ps, ApplicationID: app, RoomID: room, Key: NewKey()})
}
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	actor, err := h.a.ActorID(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	b, err := h.s.Create(r.Context(), actor, r.PostForm.Get("application_id"), r.PostForm.Get("room_id"), r.PostForm.Get("bed_id"), r.PostForm.Get("operation_key"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	http.Redirect(w, r, b.URL(), 303)
}
func (h *Handler) Detail(staff bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, err := h.a.ActorID(r)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		v, err := h.s.Workspace(r.Context(), actor, r.PathValue("bookingID"), staff)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		h.render(w, r, page{Detail: true, Staff: staff, Workspace: v, Key: NewKey()})
	})
}
func (h *Handler) Change(staff bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, err := h.a.ActorID(r)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		version, err := strconv.ParseInt(r.PostForm.Get("version"), 10, 64)
		if err != nil {
			h.fail(w, r, ErrValidation)
			return
		}
		b, err := h.s.Change(r.Context(), actor, r.PathValue("bookingID"), r.PathValue("action"), r.PostForm.Get("basis"), r.PostForm.Get("operation_key"), version, staff)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		target := b.URL()
		if staff {
			target = "/staff" + target
		}
		http.Redirect(w, r, target, 303)
	})
}
