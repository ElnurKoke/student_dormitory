package bookings

import (
	"context"
	"database/sql"
	"errors"
	"github.com/mattn/go-sqlite3"
	"strconv"
	"student_dormitory/internal/platform/database"
)

type queryer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}
type Repository struct {
	db *sql.DB
	q  queryer
}

func NewRepository(db *sql.DB) *Repository          { return &Repository{db, db} }
func (r *Repository) WithTx(tx *sql.Tx) *Repository { return &Repository{r.db, tx} }
func (r *Repository) Read(ctx context.Context, fn func(*Repository, *sql.Tx) error) error {
	return database.WithinTx(ctx, r.db, func(ctx context.Context, tx *sql.Tx) error { return fn(r.WithTx(tx), tx) })
}

const cols = `id,user_id,application_id,bed_id,dormitory_id,state,started_at,expires_at,warning_at,extension_seconds,extended,warned,version,contract_active,residence_active`

func scan(row interface{ Scan(...any) error }) (Booking, error) {
	var b Booking
	err := row.Scan(&b.ID, &b.UserID, &b.ApplicationID, &b.BedID, &b.DormitoryID, &b.State, &b.StartedAt, &b.ExpiresAt, &b.WarningAt, &b.ExtensionSeconds, &b.Extended, &b.Warned, &b.Version, &b.ContractActive, &b.ResidenceActive)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return b, err
}
func (r *Repository) Get(ctx context.Context, id string) (Booking, error) {
	return scan(r.q.QueryRowContext(ctx, `SELECT `+cols+` FROM bookings WHERE id=?`, id))
}
func (r *Repository) List(ctx context.Context, user string) ([]Booking, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT `+cols+` FROM bookings WHERE (?='' OR user_id=?) ORDER BY started_at DESC,id`, user, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Booking
	for rows.Next() {
		b, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
func (r *Repository) Insert(ctx context.Context, b Booking) error {
	_, err := r.q.ExecContext(ctx, `INSERT INTO bookings(id,user_id,application_id,bed_id,dormitory_id,state,started_at,expires_at,warning_at,extension_seconds) VALUES (?,?,?,?,?,'pending',?,?,?,?)`, b.ID, b.UserID, b.ApplicationID, b.BedID, b.DormitoryID, b.StartedAt, b.ExpiresAt, b.WarningAt, b.ExtensionSeconds)
	return constraint(err)
}
func constraint(err error) error {
	var e sqlite3.Error
	if errors.As(err, &e) && (e.ExtendedCode == sqlite3.ErrConstraintUnique || e.ExtendedCode == sqlite3.ErrConstraintPrimaryKey) {
		return ErrConflict
	}
	return err
}
func (r *Repository) Update(ctx context.Context, b Booking) error {
	res, err := r.q.ExecContext(ctx, `UPDATE bookings SET state=?,expires_at=?,warning_at=?,extended=?,warned=?,version=version+1 WHERE id=? AND version=?`, b.State, b.ExpiresAt, b.WarningAt, b.Extended, b.Warned, b.ID, b.Version)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return ErrConflict
	}
	return err
}
func (r *Repository) Replay(ctx context.Context, user, key, action string) (Booking, error) {
	var id, stored string
	err := r.q.QueryRowContext(ctx, `SELECT booking_id,action FROM booking_operations WHERE user_id=? AND operation_key=?`, user, key).Scan(&id, &stored)
	if errors.Is(err, sql.ErrNoRows) {
		return Booking{}, ErrNotFound
	}
	if err != nil {
		return Booking{}, err
	}
	if stored != action {
		return Booking{}, ErrConflict
	}
	return r.Get(ctx, id)
}
func (r *Repository) Operation(ctx context.Context, user, key, id, action string) error {
	_, err := r.q.ExecContext(ctx, `INSERT INTO booking_operations VALUES (?,?,?,?)`, user, key, id, action)
	return constraint(err)
}
func (r *Repository) History(ctx context.Context, b Booking, actor, action, basis string, at int64) error {
	_, err := r.q.ExecContext(ctx, `INSERT INTO booking_history(booking_id,actor_id,action,state,basis,occurred_at,expires_at,version) VALUES (?,?,?,?,?,?,?,?)`, b.ID, actor, action, b.State, basis, at, b.ExpiresAt, b.Version)
	return err
}
func (r *Repository) Changes(ctx context.Context, id string) ([]Change, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT actor_id,action,state,basis,occurred_at,expires_at,version FROM booking_history WHERE booking_id=? ORDER BY version`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Change
	for rows.Next() {
		var h Change
		if err := rows.Scan(&h.ActorID, &h.Action, &h.State, &h.Basis, &h.At, &h.ExpiresAt, &h.Version); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
func (r *Repository) Notify(ctx context.Context, b Booking, kind string, at int64) error {
	key := b.ID + ":" + kind
	if kind == "warning" {
		key += ":" + strconv.FormatInt(b.ExpiresAt, 10)
	}
	_, err := r.q.ExecContext(ctx, `INSERT INTO placement_notifications(user_id,application_id,kind,event_key,created_at) VALUES (?,?,?,?,strftime('%Y-%m-%dT%H:%M:%SZ',?,'unixepoch')) ON CONFLICT(event_key) DO NOTHING`, b.UserID, b.ApplicationID, "booking_"+kind, key, at)
	return err
}
func (r *Repository) Due(ctx context.Context, at int64) ([]string, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT id FROM bookings WHERE state='pending' AND (expires_at<=? OR (warning_at<=? AND warned=0)) ORDER BY expires_at,id`, at, at)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
