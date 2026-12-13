package inventory

import (
	"context"
	"database/sql"
)

// BookingPlace exposes only the inventory data needed by the booking module.
type BookingPlace struct{ ID, RoomID, DormitoryID, Dormitory, Building, Floor, Room, Number, Status, BookingID string }

// BookingLocation identifies a booked place for display, including archived
// inventory. It does not grant availability or authorize a booking operation.
type BookingLocation struct {
	Dormitory, Building, RoomNumber, PlaceNumber string
}

func (r *Repository) BookingLocationTx(ctx context.Context, tx *sql.Tx, bedID, dormitoryID string) (BookingLocation, error) {
	var location BookingLocation
	err := tx.QueryRowContext(ctx, `SELECT d.name,b.name,r.number,p.number
		FROM inventory_beds p JOIN inventory_rooms r ON r.id=p.room_id
		JOIN inventory_floors f ON f.id=r.floor_id
		JOIN inventory_buildings b ON b.id=f.building_id
		JOIN inventory_dormitories d ON d.id=b.dormitory_id
		WHERE p.id=? AND d.id=?`, bedID, dormitoryID).Scan(
		&location.Dormitory, &location.Building, &location.RoomNumber, &location.PlaceNumber)
	if err == sql.ErrNoRows {
		err = ErrNotFound
	}
	return location, err
}

const bookingPlacesSQL = `SELECT p.id,r.id,d.id,d.name,b.name,f.number,r.number,p.number,p.status,COALESCE(p.booking_id,'') FROM inventory_beds p JOIN inventory_rooms r ON r.id=p.room_id JOIN inventory_floors f ON f.id=r.floor_id JOIN inventory_buildings b ON b.id=f.building_id JOIN inventory_dormitories d ON d.id=b.dormitory_id WHERE p.archived=0 AND r.archived=0 AND f.archived=0 AND b.archived=0 AND d.archived=0`

func (r *Repository) BookingPlacesTx(ctx context.Context, tx *sql.Tx, room string) ([]BookingPlace, error) {
	rows, err := tx.QueryContext(ctx, bookingPlacesSQL+` AND d.published=1 AND (?='' OR r.id=?) ORDER BY d.name,b.name,f.number,r.number,p.number`, room, room)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BookingPlace
	for rows.Next() {
		var p BookingPlace
		if err := rows.Scan(&p.ID, &p.RoomID, &p.DormitoryID, &p.Dormitory, &p.Building, &p.Floor, &p.Room, &p.Number, &p.Status, &p.BookingID); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
func (r *Repository) BookingPlaceTx(ctx context.Context, tx *sql.Tx, id string) (BookingPlace, error) {
	var p BookingPlace
	err := tx.QueryRowContext(ctx, bookingPlacesSQL+` AND p.id=?`, id).Scan(&p.ID, &p.RoomID, &p.DormitoryID, &p.Dormitory, &p.Building, &p.Floor, &p.Room, &p.Number, &p.Status, &p.BookingID)
	if err == sql.ErrNoRows {
		err = ErrNotFound
	}
	return p, err
}
func (r *Repository) ReserveBookingTx(ctx context.Context, tx *sql.Tx, actor, id, booking string) error {
	var published bool
	if err := tx.QueryRowContext(ctx, `SELECT d.published FROM inventory_beds p JOIN inventory_rooms r ON r.id=p.room_id JOIN inventory_floors f ON f.id=r.floor_id JOIN inventory_buildings b ON b.id=f.building_id JOIN inventory_dormitories d ON d.id=b.dormitory_id WHERE p.id=? AND p.archived=0 AND r.archived=0 AND f.archived=0 AND b.archived=0 AND d.archived=0`, id).Scan(&published); err != nil {
		return err
	}
	if !published {
		return ErrConflict
	}
	res, err := tx.ExecContext(ctx, `UPDATE inventory_beds SET status='reserved',booking_id=?,version=version+1,updated_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE id=? AND status='free' AND booking_id IS NULL AND archived=0`, booking, id)
	if err != nil {
		return err
	}
	if err := changed(res); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO inventory_bed_history(bed_id,version,action,old_status,new_status,basis,actor_id,occurred_at) SELECT id,version,'status_changed','free','reserved',?, ?,updated_at FROM inventory_beds WHERE id=?`, "booking:"+booking, actor, id)
	return err
}
func (r *Repository) ReleaseBookingTx(ctx context.Context, tx *sql.Tx, actor, id, booking string) error {
	// Never free another reservation or an occupied place.
	res, err := tx.ExecContext(ctx, `UPDATE inventory_beds SET status='free',booking_id=NULL,version=version+1,updated_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE id=? AND status='reserved' AND booking_id=?`, id, booking)
	if err != nil {
		return err
	}
	if err := changed(res); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO inventory_bed_history(bed_id,version,action,old_status,new_status,basis,actor_id,system_actor,occurred_at) SELECT id,version,'status_changed','reserved','free',?,NULLIF(?,'system:bookings'),CASE WHEN ?='system:bookings' THEN 'system:bookings' ELSE '' END,updated_at FROM inventory_beds WHERE id=?`, "booking:"+booking, actor, actor, id)
	return err
}
func (p BookingPlace) StatusLabel() string { return BedStatus(p.Status).Label() }
