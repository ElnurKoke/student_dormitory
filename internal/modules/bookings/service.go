package bookings

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"student_dormitory/internal/modules/audit"
	"student_dormitory/internal/modules/auth"
	"student_dormitory/internal/modules/inventory"
	"student_dormitory/internal/platform/requestid"
	"time"
	"unicode/utf8"
)

type Authorizer interface {
	AuthorizeTx(context.Context, *sql.Tx, string, string, string) error
	AssignedDormitoriesTx(context.Context, *sql.Tx, string, string) ([]string, error)
}
type PlacementRights interface {
	PlacementYearTx(context.Context, *sql.Tx, string, string, time.Time) (int, error)
}
type Fund interface {
	BookingLocationTx(context.Context, *sql.Tx, string, string) (inventory.BookingLocation, error)
	BookingPlacesTx(context.Context, *sql.Tx, string) ([]inventory.BookingPlace, error)
	BookingPlaceTx(context.Context, *sql.Tx, string) (inventory.BookingPlace, error)
	ReserveBookingTx(context.Context, *sql.Tx, string, string, string) error
	ReleaseBookingTx(context.Context, *sql.Tx, string, string, string) error
}
type Service struct {
	repo        *Repository
	permissions Authorizer
	rights      PlacementRights
	fund        Fund
	audit       *audit.Recorder
	policy      Policy
	now         func() time.Time
}

func NewService(r *Repository, p Authorizer, rights PlacementRights, fund Fund, a *audit.Recorder, policy Policy) (*Service, error) {
	if !policy.Valid() {
		return nil, ErrValidation
	}
	return &Service{r, p, rights, fund, a, policy, time.Now}, nil
}
func NewKey() string {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("random source unavailable")
	}
	return hex.EncodeToString(b[:])
}
func validKey(s string) bool {
	if len(s) != 48 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
func validBasis(s string) bool {
	return strings.TrimSpace(s) != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= 1000 && !strings.ContainsRune(s, 0)
}
func (s *Service) right(ctx context.Context, tx *sql.Tx, user, id string) error {
	_, err := s.rights.PlacementYearTx(ctx, tx, user, id, s.now())
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return ErrRight
	}
	return nil
}
func event(actor string, b Booking, action string) audit.Event {
	return audit.Event{ActorID: actor, ObjectType: "booking", ObjectID: b.ID, Action: "bookings." + action, Result: "success", DormitoryID: b.DormitoryID}
}
func (s *Service) Places(ctx context.Context, actor, application, room string) ([]inventory.BookingPlace, error) {
	var out []inventory.BookingPlace
	err := s.repo.Read(ctx, func(r *Repository, tx *sql.Tx) error {
		if err := s.permissions.AuthorizeTx(ctx, tx, actor, "bookings.own", ""); err != nil {
			return err
		}
		if err := s.right(ctx, tx, actor, application); err != nil {
			return err
		}
		var err error
		out, err = s.fund.BookingPlacesTx(ctx, tx, room)
		return err
	})
	return out, err
}
func (s *Service) Create(ctx context.Context, actor, application, room, bed, key string) (Booking, error) {
	if !validKey(key) {
		return Booking{}, ErrValidation
	}
	var out Booking
	action := "create:" + application + ":" + room + ":" + bed
	err := s.audit.RecordChange(ctx, func(ctx context.Context, tx *sql.Tx) (audit.Event, error) {
		if err := s.permissions.AuthorizeTx(ctx, tx, actor, "bookings.own", ""); err != nil {
			return audit.Event{}, err
		}
		r := s.repo.WithTx(tx)
		replay, err := r.Replay(ctx, actor, key, action)
		if err == nil {
			if replay.UserID != actor {
				return audit.Event{}, auth.ErrForbidden
			}
			out = replay
			return audit.Event{}, errReplay
		}
		if !errors.Is(err, ErrNotFound) {
			return audit.Event{}, err
		}
		if err := s.right(ctx, tx, actor, application); err != nil {
			return audit.Event{}, err
		}
		p, err := s.fund.BookingPlaceTx(ctx, tx, bed)
		if err != nil {
			return audit.Event{}, ErrConflict
		}
		if p.Status != "free" || p.RoomID != room {
			return audit.Event{}, ErrConflict
		}
		at := s.now().UTC().Unix()
		out = Booking{ID: NewKey(), UserID: actor, ApplicationID: application, BedID: bed, DormitoryID: p.DormitoryID, State: "pending", StartedAt: at, ExpiresAt: at + int64(s.policy.Duration/time.Second), ExtensionSeconds: int64(s.policy.Extension / time.Second), Version: 1}
		out.WarningAt = out.ExpiresAt - int64(s.policy.Warning/time.Second)
		if err := r.Insert(ctx, out); err != nil {
			return audit.Event{}, err
		}
		if err := s.fund.ReserveBookingTx(ctx, tx, actor, bed, out.ID); err != nil {
			return audit.Event{}, err
		}
		if err := r.Operation(ctx, actor, key, out.ID, action); err != nil {
			return audit.Event{}, err
		}
		if err := r.History(ctx, out, actor, "created", "", at); err != nil {
			return audit.Event{}, err
		}
		if err := r.Notify(ctx, out, "created", at); err != nil {
			return audit.Event{}, err
		}
		return event(actor, out, "created"), nil
	})
	if errors.Is(err, errReplay) {
		err = nil
	}
	return out, err
}
func (s *Service) access(ctx context.Context, tx *sql.Tx, actor string, b Booking, staff bool) error {
	if staff {
		return s.permissions.AuthorizeTx(ctx, tx, actor, "bookings.manage", b.DormitoryID)
	}
	if err := s.permissions.AuthorizeTx(ctx, tx, actor, "bookings.own", ""); err != nil {
		return err
	}
	if b.UserID != actor {
		return ErrNotFound
	}
	return nil
}
func (s *Service) Workspace(ctx context.Context, actor, id string, staff bool) (Workspace, error) {
	var w Workspace
	err := s.repo.Read(ctx, func(r *Repository, tx *sql.Tx) error {
		b, err := r.Get(ctx, id)
		if err != nil {
			return err
		}
		if err := s.access(ctx, tx, actor, b, staff); err != nil {
			return err
		}
		b.Place, err = s.fund.BookingLocationTx(ctx, tx, b.BedID, b.DormitoryID)
		if err != nil {
			return err
		}
		w.Booking = b
		w.Staff = staff
		w.History, err = r.Changes(ctx, id)
		return err
	})
	return w, err
}
func (s *Service) List(ctx context.Context, actor string, staff bool) ([]Booking, error) {
	var out []Booking
	err := s.repo.Read(ctx, func(r *Repository, tx *sql.Tx) error {
		user := actor
		if staff {
			ids, err := s.permissions.AssignedDormitoriesTx(ctx, tx, actor, "bookings.manage")
			if err != nil {
				return err
			}
			if len(ids) == 0 {
				return auth.ErrForbidden
			}
			user = ""
		} else {
			if err := s.permissions.AuthorizeTx(ctx, tx, actor, "bookings.own", ""); err != nil {
				return err
			}
		}
		all, err := r.List(ctx, user)
		if err != nil {
			return err
		}
		if staff {
			if err := s.permissions.AuthorizeTx(ctx, tx, actor, "account.read", ""); err != nil {
				return err
			}
		}
		for _, b := range all {
			if err := s.access(ctx, tx, actor, b, staff); err != nil {
				if staff && errors.Is(err, auth.ErrForbidden) {
					continue
				}
				return err
			}
			b.Place, err = s.fund.BookingLocationTx(ctx, tx, b.BedID, b.DormitoryID)
			if err != nil {
				return err
			}
			out = append(out, b)
		}
		return nil
	})
	return out, err
}
func (s *Service) Change(ctx context.Context, actor, id, action, basis, key string, version int64, staff bool) (Booking, error) {
	if !validKey(key) || (action != "confirm" && action != "cancel" && action != "extend") {
		return Booking{}, ErrValidation
	}
	if (staff || action != "cancel") && !validBasis(basis) {
		return Booking{}, ErrValidation
	}
	if !staff && action != "cancel" {
		return Booking{}, auth.ErrForbidden
	}
	var out Booking
	operation := action + ":" + id
	err := s.audit.RecordChange(ctx, func(ctx context.Context, tx *sql.Tx) (audit.Event, error) {
		r := s.repo.WithTx(tx)
		b, err := r.Get(ctx, id)
		if err != nil {
			return audit.Event{}, err
		}
		if err := s.access(ctx, tx, actor, b, staff); err != nil {
			return audit.Event{}, err
		}
		replay, err := r.Replay(ctx, actor, key, operation)
		if err == nil {
			out = replay
			return audit.Event{}, errReplay
		}
		if !errors.Is(err, ErrNotFound) {
			return audit.Event{}, err
		}
		at := s.now().Unix()
		if b.Version != version {
			return audit.Event{}, ErrConflict
		}
		switch action {
		case "confirm":
			if b.State != "pending" || at >= b.ExpiresAt {
				return audit.Event{}, ErrConflict
			}
			if err := s.right(ctx, tx, b.UserID, b.ApplicationID); err != nil {
				return audit.Event{}, err
			}
			p, err := s.fund.BookingPlaceTx(ctx, tx, b.BedID)
			if err != nil || (p.Status != "reserved" || p.BookingID != b.ID) {
				return audit.Event{}, ErrConflict
			}
			b.State = "confirmed"
		case "extend":
			if b.State != "pending" || b.Extended || at >= b.ExpiresAt {
				return audit.Event{}, ErrConflict
			}
			if err := s.right(ctx, tx, b.UserID, b.ApplicationID); err != nil {
				return audit.Event{}, err
			}
			b.ExpiresAt += b.ExtensionSeconds
			b.WarningAt += b.ExtensionSeconds
			b.Extended = true
			b.Warned = false
		case "cancel":
			if b.State != "pending" && !(staff && b.State == "confirmed") {
				return audit.Event{}, ErrConflict
			}
			if b.ContractActive || b.ResidenceActive {
				return audit.Event{}, ErrConflict
			}
			if err := s.fund.ReleaseBookingTx(ctx, tx, actor, b.BedID, b.ID); err != nil {
				return audit.Event{}, err
			}
			b.State = "cancelled"
		}
		if err := r.Update(ctx, b); err != nil {
			return audit.Event{}, err
		}
		b.Version++
		if err := r.Operation(ctx, actor, key, id, operation); err != nil {
			return audit.Event{}, err
		}
		if err := r.History(ctx, b, actor, action, strings.TrimSpace(basis), at); err != nil {
			return audit.Event{}, err
		}
		if err := r.Notify(ctx, b, action, at); err != nil {
			return audit.Event{}, err
		}
		out = b
		return event(actor, b, action), nil
	})
	if errors.Is(err, errReplay) {
		err = nil
	}
	return out, err
}

// ProcessDue uses the same write lock as confirmation. The transaction rechecks
// state and deadline; repeated ticks have no effect on confirmed/realized records.
func (s *Service) ProcessDue(ctx context.Context) error {
	ids, err := s.repo.Due(ctx, s.now().Unix())
	if err != nil {
		return err
	}
	for _, id := range ids {
		err := s.audit.RecordChange(ctx, func(ctx context.Context, tx *sql.Tx) (audit.Event, error) {
			r := s.repo.WithTx(tx)
			b, err := r.Get(ctx, id)
			if err != nil {
				return audit.Event{}, err
			}
			at := s.now().Unix()
			if b.State != "pending" || b.ContractActive || b.ResidenceActive {
				return audit.Event{}, errReplay
			}
			action := "warning"
			if at >= b.ExpiresAt {
				if err := s.fund.ReleaseBookingTx(ctx, tx, "system:bookings", b.BedID, b.ID); err != nil {
					return audit.Event{}, err
				}
				b.State = "expired"
				action = "expired"
			} else if at >= b.WarningAt && !b.Warned {
				b.Warned = true
			} else {
				return audit.Event{}, errReplay
			}
			if err := r.Update(ctx, b); err != nil {
				return audit.Event{}, err
			}
			b.Version++
			if err := r.History(ctx, b, "system:bookings", action, "", at); err != nil {
				return audit.Event{}, err
			}
			if err := r.Notify(ctx, b, action, at); err != nil {
				return audit.Event{}, err
			}
			e := event("system:bookings", b, action)
			if requestid.FromContext(ctx) == "" {
				e.RequestID = requestid.New()
			}
			return e, nil
		})
		if err != nil && !errors.Is(err, errReplay) {
			return err
		}
	}
	return nil
}
