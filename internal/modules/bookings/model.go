package bookings

import (
	"errors"
	"student_dormitory/internal/modules/inventory"
	"time"
)

var ErrNotFound = errors.New("booking not found")
var ErrConflict = errors.New("booking unavailable or stale")
var ErrValidation = errors.New("invalid booking input")
var ErrRight = errors.New("effective placement approval required")
var errReplay = errors.New("operation already applied")

type Policy struct{ Duration, Warning, Extension time.Duration }

func (p Policy) Valid() bool {
	return p.Duration >= time.Second && p.Warning >= time.Second && p.Extension >= time.Second && p.Warning < p.Duration && p.Duration <= 366*24*time.Hour && p.Extension <= 366*24*time.Hour
}

type Booking struct {
	Place                                                      inventory.BookingLocation
	ID, UserID, ApplicationID, BedID, DormitoryID, State       string
	StartedAt, ExpiresAt, WarningAt, ExtensionSeconds, Version int64
	Extended, Warned, ContractActive, ResidenceActive          bool
}

func (b Booking) URL() string { return "/bookings/" + b.ID }
func (b Booking) Label() string {
	switch b.State {
	case "pending":
		return "Ожидает подтверждения"
	case "confirmed":
		return "Бронь подтверждена"
	case "cancelled":
		return "Бронь отменена"
	case "expired":
		return "Бронь истекла"
	case "realized":
		return "Реализована заселением"
	}
	return b.State
}
func (b Booking) Pending() bool   { return b.State == "pending" }
func (b Booking) Confirmed() bool { return b.State == "confirmed" }

type Change struct {
	ActorID, Action, State, Basis string
	At, ExpiresAt, Version        int64
}
type Workspace struct {
	Booking Booking
	History []Change
	Staff   bool
	Key     string
}

func (c Change) Label() string {
	switch c.Action {
	case "created":
		return "Бронь создана"
	case "confirm":
		return "Бронь подтверждена"
	case "cancel":
		return "Бронь отменена"
	case "extend":
		return "Бронь продлена"
	case "warning":
		return "Срок брони скоро истекает"
	case "expired":
		return "Бронь истекла"
	}
	return c.Action
}
func (c Change) StateLabel() string { return (Booking{State: c.State}).Label() }
