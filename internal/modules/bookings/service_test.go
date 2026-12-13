package bookings

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"student_dormitory/internal/modules/applications"
	"student_dormitory/internal/modules/audit"
	"student_dormitory/internal/modules/auth"
	"student_dormitory/internal/modules/inventory"
	"student_dormitory/internal/platform/database"
	"student_dormitory/internal/platform/requestid"
	"sync"
	"testing"
	"time"
)

type fixture struct {
	s         *Service
	apps      *applications.Service
	committee *applications.CommitteeService
	review    *applications.ReviewService
	db        *sql.DB
	ctx       context.Context
	now       time.Time
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := requestid.WithID(context.Background(), "booking-test")
	db, err := database.Open(ctx, filepath.Join(t.TempDir(), "book.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for id, role := range map[string]string{"one": "student", "two": "student", "chair": "administration", "reviewer": "registry_staff", "member": "commandant", "outsider": "commandant", "admin": "system_admin"} {
		mustExec(t, db, `INSERT INTO auth_users(id,display_name) VALUES (?,?)`, id, id)
		mustExec(t, db, `INSERT INTO auth_user_roles VALUES (?,?)`, id, role)
	}
	mustExec(t, db, `INSERT INTO auth_user_dormitories VALUES ('member','d')`)
	for _, q := range []string{
		`INSERT INTO inventory_dormitories(id,name,address,operator,use_basis,contacts,published) VALUES ('d','Dorm','Address','University','basis','contact',1)`,
		`INSERT INTO inventory_buildings(id,dormitory_id,name) VALUES ('b','d','B')`,
		`INSERT INTO inventory_floors(id,building_id,number) VALUES ('f','b','1')`,
		`INSERT INTO inventory_rooms(id,floor_id,number,capacity,area_hundredths,equipment,sanitary,accessible,price_minor,currency,price_period) VALUES ('r','f','101',3,2000,'bed','shower',0,100,'KZT','month')`,
		`INSERT INTO inventory_beds(id,room_id,number) VALUES ('bed1','r','1'),('bed2','r','2'),('bed3','r','3')`} {
		mustExec(t, db, q)
	}
	recorder := audit.NewRecorder(db)
	identity := auth.NewService(auth.NewRepository(db), recorder, auth.Options{})
	apps := applications.NewService(applications.NewRepository(db), identity, recorder, identity)
	s, err := NewService(NewRepository(db), identity, apps, inventory.NewRepository(db), recorder, Policy{48 * time.Hour, 6 * time.Hour, 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{s: s, apps: apps, committee: applications.NewCommitteeService(apps, identity), review: applications.NewReviewService(apps, identity), db: db, ctx: ctx, now: time.Now().UTC().Truncate(time.Second)}
	s.now = func() time.Time { return f.now }
	if err := f.committee.Configure(ctx, "chair", []string{"chair", "reviewer", "member"}, "chair"); err != nil {
		t.Fatal(err)
	}
	return f
}
func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), q, args...); err != nil {
		t.Fatal(err)
	}
}
func count(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
func (f *fixture) application(t *testing.T, user string) applications.Application {
	t.Helper()
	a, err := f.apps.Create(f.ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.apps.Edit(f.ctx, user, a.ID, applications.Input{Name: "Student", Email: "student@example.test", Group: "G1", Request: "Residence please"}, a.Version); err != nil {
		t.Fatal(err)
	}
	a, _, err = f.apps.Detail(f.ctx, user, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	a, err = f.apps.Submit(f.ctx, user, a.ID, a.SubmitKey, applications.ConsentVersion, true, a.Version)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.review.Assign(f.ctx, "chair", a.ID, "reviewer", a.Version); err != nil {
		t.Fatal(err)
	}
	a, _, _ = f.apps.Detail(f.ctx, user, a.ID)
	if err := f.review.Review(f.ctx, "reviewer", a.ID, "completed", "checked manually", true, a.Version); err != nil {
		t.Fatal(err)
	}
	a, _, _ = f.apps.Detail(f.ctx, user, a.ID)
	return a
}
func (f *fixture) approve(t *testing.T, a applications.Application) applications.Case {
	t.Helper()
	c, err := f.committee.Open(f.ctx, "chair", a.ID, "Test consideration")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.committee.Vote(f.ctx, "chair", c.ID, "yes", 1); err != nil {
		t.Fatal(err)
	}
	if err := f.committee.Vote(f.ctx, "reviewer", c.ID, "yes", 2); err != nil {
		t.Fatal(err)
	}
	if err := f.committee.Finalize(f.ctx, "chair", c.ID, "Entitled to residence", 3); err != nil {
		t.Fatal(err)
	}
	f.now = time.Now().UTC()
	return c
}
func (f *fixture) book(t *testing.T, a applications.Application, bed string) Booking {
	t.Helper()
	b, err := f.s.Create(f.ctx, a.UserID, a.ID, "r", bed, NewKey())
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func (f *fixture) state(t *testing.T, id string) Booking {
	t.Helper()
	b, err := f.s.repo.Get(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBookingLocationsKeepRoomAndPlaceNumbersSeparate(t *testing.T) {
	f := setup(t)
	for i, user := range []string{"one", "two"} {
		a := f.application(t, user)
		f.approve(t, a)
		bed := []string{"bed1", "bed2"}[i]
		b := f.book(t, a, bed)
		w, err := f.s.Workspace(f.ctx, user, b.ID, false)
		if err != nil || w.Booking.Place != (inventory.BookingLocation{Dormitory: "Dorm", Building: "B", RoomNumber: "101", PlaceNumber: []string{"1", "2"}[i]}) {
			t.Fatalf("incorrect booking location: %+v, %v", w.Booking.Place, err)
		}
		if _, err := f.s.Change(f.ctx, user, b.ID, "cancel", "", NewKey(), b.Version, false); err != nil {
			t.Fatal(err)
		}
	}
	// Historical bookings must stay readable when their inventory is no longer
	// published or active. This read must not reuse availability filters.
	for _, query := range []string{
		`UPDATE inventory_beds SET archived=1`,
		`UPDATE inventory_rooms SET archived=1`,
		`UPDATE inventory_floors SET archived=1`,
		`UPDATE inventory_buildings SET archived=1`,
		`UPDATE inventory_dormitories SET archived=1,published=0`,
	} {
		mustExec(t, f.db, query)
	}
	list, err := f.s.List(f.ctx, "member", true)
	if err != nil || len(list) != 2 {
		t.Fatalf("historical booking list: %v, %v", list, err)
	}
	seen := map[string]bool{}
	for _, b := range list {
		w, err := f.s.Workspace(f.ctx, b.UserID, b.ID, false)
		if err != nil || w.Booking.Place != b.Place || b.Place.RoomNumber != "101" || b.Place.Dormitory != "Dorm" || b.Place.Building != "B" {
			t.Fatalf("historical location missing: %+v, %v", b.Place, err)
		}
		seen[b.Place.PlaceNumber] = true
	}
	if !seen["1"] || !seen["2"] {
		t.Fatal("multiple places in one room lost their separate numbers")
	}
	if _, err := f.s.List(f.ctx, "outsider", true); !errors.Is(err, auth.ErrForbidden) {
		t.Fatal("location disclosed outside assigned dormitory", err)
	}
}

func TestBookingRequiresEffectiveDecisionAndOwnership(t *testing.T) {
	f := setup(t)
	a := f.application(t, "one")
	if _, err := f.s.Create(f.ctx, "one", a.ID, "r", "bed1", NewKey()); !errors.Is(err, ErrRight) {
		t.Fatal("verification granted booking", err)
	}
	c, err := f.committee.Open(f.ctx, "chair", a.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Create(f.ctx, "one", a.ID, "r", "bed1", NewKey()); !errors.Is(err, ErrRight) {
		t.Fatal("draft granted booking", err)
	}
	if err := f.committee.Vote(f.ctx, "chair", c.ID, "yes", 1); err != nil {
		t.Fatal(err)
	}
	if err := f.committee.Finalize(f.ctx, "chair", c.ID, "basis", 2); !errors.Is(err, applications.ErrConflict) {
		t.Fatal("no quorum accepted", err)
	}
	if err := f.committee.Vote(f.ctx, "reviewer", c.ID, "yes", 2); err != nil {
		t.Fatal(err)
	}
	if err := f.committee.Finalize(f.ctx, "chair", c.ID, "basis", 3); err != nil {
		t.Fatal(err)
	}
	f.now = time.Now().UTC()
	for _, user := range []string{"two", "admin", ""} {
		if _, err := f.s.Create(f.ctx, user, a.ID, "r", "bed1", NewKey()); err == nil {
			t.Fatal("foreign approval accepted", user)
		}
	}
	key := NewKey()
	b, err := f.s.Create(f.ctx, "one", a.ID, "r", "bed1", key)
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.s.Create(f.ctx, "one", a.ID, "r", "bed1", key)
	if err != nil || again.ID != b.ID {
		t.Fatal("replay duplicated", err)
	}
	if _, err := f.s.Create(f.ctx, "one", a.ID, "r", "bed2", key); !errors.Is(err, ErrConflict) {
		t.Fatal("rebound key", err)
	}
	for _, user := range []string{"two", "admin"} {
		if _, err := f.s.Workspace(f.ctx, user, b.ID, false); err == nil {
			t.Fatal("foreign booking read")
		}
	}
	if _, err := f.s.Change(f.ctx, "outsider", b.ID, "confirm", "basis", NewKey(), b.Version, true); !errors.Is(err, auth.ErrForbidden) {
		t.Fatal("scope bypass", err)
	}
	if count(t, f.db, `SELECT count(*) FROM inventory_beds WHERE id='bed1' AND status='reserved' AND booking_id=?`, b.ID) != 1 {
		t.Fatal("not reserved")
	}
	if count(t, f.db, `SELECT count(*) FROM bookings`) != 1 || count(t, f.db, `SELECT count(*) FROM booking_history`) != 1 {
		t.Fatal("duplicate result")
	}
}
func TestConcurrentBookingsSamePlaceAndOnePerStudent(t *testing.T) {
	for _, sameStudent := range []bool{false, true} {
		t.Run(map[bool]string{false: "same place", true: "same student"}[sameStudent], func(t *testing.T) {
			f := setup(t)
			a := f.application(t, "one")
			f.approve(t, a)
			b := a
			if !sameStudent {
				b = f.application(t, "two")
				f.approve(t, b)
			}
			var seq int
			var schemaName, dbPath string
			if err := f.db.QueryRowContext(f.ctx, `PRAGMA database_list`).Scan(&seq, &schemaName, &dbPath); err != nil {
				t.Fatal(err)
			}
			secondDB, err := database.Open(f.ctx, dbPath)
			if err != nil {
				t.Fatal(err)
			}
			defer secondDB.Close()
			recorder := audit.NewRecorder(secondDB)
			identity := auth.NewService(auth.NewRepository(secondDB), recorder, auth.Options{})
			apps := applications.NewService(applications.NewRepository(secondDB), identity, recorder, identity)
			secondService, err := NewService(NewRepository(secondDB), identity, apps, inventory.NewRepository(secondDB), recorder, f.s.policy)
			if err != nil {
				t.Fatal(err)
			}
			secondService.now = f.s.now
			var wg sync.WaitGroup
			errs := make(chan error, 2)
			start := make(chan struct{})
			for i, app := range []applications.Application{a, b} {
				bed := "bed1"
				if sameStudent && i == 1 {
					bed = "bed2"
				}
				wg.Add(1)
				svc := f.s
				if i == 1 {
					svc = secondService
				}
				go func(a applications.Application, bed string, service *Service) {
					defer wg.Done()
					<-start
					_, err := service.Create(f.ctx, a.UserID, a.ID, "r", bed, NewKey())
					errs <- err
				}(app, bed, svc)
			}
			close(start)
			wg.Wait()
			close(errs)
			success, conflict := 0, 0
			for err := range errs {
				if err == nil {
					success++
				} else if errors.Is(err, ErrConflict) {
					conflict++
				} else {
					t.Fatal(err)
				}
			}
			if success != 1 || conflict != 1 || count(t, f.db, `SELECT count(*) FROM bookings WHERE state='pending'`) != 1 {
				t.Fatal(success, conflict)
			}
		})
	}
}
func TestWarningExtensionExpirationAndReplay(t *testing.T) {
	f := setup(t)
	a := f.application(t, "one")
	f.approve(t, a)
	b := f.book(t, a, "bed1")
	f.now = time.Unix(b.WarningAt, 0)
	for i := 0; i < 2; i++ {
		if err := f.s.ProcessDue(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if count(t, f.db, `SELECT count(*) FROM placement_notifications WHERE kind='booking_warning'`) != 1 {
		t.Fatal("duplicate warning")
	}
	b = f.state(t, b.ID)
	key := NewKey()
	extended, err := f.s.Change(f.ctx, "member", b.ID, "extend", "Need extra day", key, b.Version, true)
	if err != nil {
		t.Fatal(err)
	}
	if extended.ExpiresAt != b.ExpiresAt+86400 || extended.WarningAt != b.WarningAt+86400 {
		t.Fatal("wrong extension")
	}
	if _, err := f.s.Change(f.ctx, "member", b.ID, "extend", "Need extra day", key, b.Version, true); err != nil {
		t.Fatal("extension replay", err)
	}
	if _, err := f.s.Change(f.ctx, "member", b.ID, "extend", "Again", NewKey(), extended.Version, true); !errors.Is(err, ErrConflict) {
		t.Fatal("extended twice", err)
	}
	// Policy changes apply to future bookings, not these stored deadlines.
	f.s.policy = Policy{time.Hour, time.Minute, time.Hour}
	f.now = time.Unix(extended.WarningAt, 0)
	if err := f.s.ProcessDue(f.ctx); err != nil {
		t.Fatal(err)
	}
	if count(t, f.db, `SELECT count(*) FROM placement_notifications WHERE kind='booking_warning'`) != 2 {
		t.Fatal("missing adjusted warning")
	}
	f.now = time.Unix(extended.ExpiresAt, 0)
	for i := 0; i < 2; i++ {
		if err := f.s.ProcessDue(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if f.state(t, b.ID).State != "expired" || count(t, f.db, `SELECT count(*) FROM inventory_beds WHERE id='bed1' AND status='free' AND booking_id IS NULL`) != 1 {
		t.Fatal("expiry not atomic")
	}
	if count(t, f.db, `SELECT count(*) FROM booking_history WHERE action='expired'`) != 1 {
		t.Fatal("duplicate expiry")
	}
	next := f.book(t, a, "bed1")
	if err := f.s.ProcessDue(f.ctx); err != nil {
		t.Fatal(err)
	}
	if f.state(t, next.ID).State != "pending" {
		t.Fatal("old expiry freed new booking")
	}
}
func TestConfirmedReservationNeverExpiresAndCancellationGuards(t *testing.T) {
	f := setup(t)
	a := f.application(t, "one")
	f.approve(t, a)
	b := f.book(t, a, "bed1")
	key := NewKey()
	confirmed, err := f.s.Change(f.ctx, "member", b.ID, "confirm", "Preparing contract", key, b.Version, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Change(f.ctx, "member", b.ID, "confirm", "Preparing contract", key, b.Version, true); err != nil {
		t.Fatal("confirm replay", err)
	}
	f.now = time.Unix(b.ExpiresAt+3600, 0)
	if err := f.s.ProcessDue(f.ctx); err != nil {
		t.Fatal(err)
	}
	if f.state(t, b.ID).State != "confirmed" || count(t, f.db, `SELECT count(*) FROM inventory_beds WHERE id='bed1' AND status='reserved'`) != 1 {
		t.Fatal("confirmed reservation expired")
	}
	if _, err := f.s.Change(f.ctx, "one", b.ID, "cancel", "", NewKey(), confirmed.Version, false); !errors.Is(err, ErrConflict) {
		t.Fatal("student cancelled confirmed booking", err)
	}
	for _, field := range []string{"contract_active", "residence_active"} {
		mustExec(t, f.db, `UPDATE bookings SET `+field+`=1 WHERE id=?`, b.ID)
		if _, err := f.s.Change(f.ctx, "member", b.ID, "cancel", "basis", NewKey(), confirmed.Version, true); !errors.Is(err, ErrConflict) {
			t.Fatal("cancelled allocated residence", err)
		}
		mustExec(t, f.db, `UPDATE bookings SET `+field+`=0 WHERE id=?`, b.ID)
	}
	cancelled, err := f.s.Change(f.ctx, "member", b.ID, "cancel", "Contract process stopped", NewKey(), confirmed.Version, true)
	if err != nil || cancelled.State != "cancelled" {
		t.Fatal(err)
	}
	if count(t, f.db, `SELECT count(*) FROM inventory_beds WHERE id='bed1' AND status='free'`) != 1 {
		t.Fatal("cancel did not free place")
	}
}
func TestTransactionFailuresLeaveNoPartialBooking(t *testing.T) {
	f := setup(t)
	a := f.application(t, "one")
	f.approve(t, a)
	for _, table := range []string{"booking_operations", "booking_history", "inventory_bed_history", "placement_notifications", "audit_events"} {
		mustExec(t, f.db, `CREATE TRIGGER fail_booking BEFORE INSERT ON `+table+` BEGIN SELECT RAISE(ABORT,'failure'); END`)
		if _, err := f.s.Create(f.ctx, "one", a.ID, "r", "bed1", NewKey()); err == nil {
			t.Fatal("created without", table)
		}
		if count(t, f.db, `SELECT count(*) FROM bookings`) != 0 || count(t, f.db, `SELECT count(*) FROM inventory_beds WHERE status='reserved'`) != 0 {
			t.Fatal("partial create", table)
		}
		mustExec(t, f.db, `DROP TRIGGER fail_booking`)
	}
	b := f.book(t, a, "bed1")
	f.now = time.Unix(b.ExpiresAt, 0)
	for _, table := range []string{"booking_history", "inventory_bed_history", "placement_notifications", "audit_events"} {
		mustExec(t, f.db, `CREATE TRIGGER fail_expiry BEFORE INSERT ON `+table+` BEGIN SELECT RAISE(ABORT,'failure'); END`)
		if err := f.s.ProcessDue(f.ctx); err == nil {
			t.Fatal("expired without", table)
		}
		if f.state(t, b.ID).State != "pending" || count(t, f.db, `SELECT count(*) FROM inventory_beds WHERE status='reserved'`) != 1 {
			t.Fatal("partial expiry", table)
		}
		mustExec(t, f.db, `DROP TRIGGER fail_expiry`)
	}
}
func TestConfirmExpirationRaceAtDeadline(t *testing.T) {
	f := setup(t)
	a := f.application(t, "one")
	f.approve(t, a)
	b := f.book(t, a, "bed1")
	f.now = time.Unix(b.ExpiresAt, 0)
	var wg sync.WaitGroup
	wg.Add(2)
	var confirmErr, expiryErr error
	go func() {
		defer wg.Done()
		_, confirmErr = f.s.Change(f.ctx, "member", b.ID, "confirm", "basis", NewKey(), b.Version, true)
	}()
	go func() { defer wg.Done(); expiryErr = f.s.ProcessDue(f.ctx) }()
	wg.Wait()
	if !errors.Is(confirmErr, ErrConflict) || expiryErr != nil || f.state(t, b.ID).State != "expired" {
		t.Fatal(confirmErr, expiryErr)
	}
}
func TestRevocationYearAndChangedEvidenceInvalidateRights(t *testing.T) {
	for _, mode := range []string{"revoke", "year", "evidence", "future-effective"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t)
			a := f.application(t, "one")
			c := f.approve(t, a)
			switch mode {
			case "revoke":
				if err := f.committee.End(f.ctx, "chair", c.ID, "revoked", "basis", 4); err != nil {
					t.Fatal(err)
				}
			case "year":
				f.now = f.now.AddDate(1, 0, 0)
			case "future-effective":
				mustExec(t, f.db, `UPDATE commission_cases SET effective_at=? WHERE id=?`, f.now.Add(time.Hour).Format(time.RFC3339Nano), c.ID)
			case "evidence":
				mustExec(t, f.db, `UPDATE applications SET content_revision=content_revision+1 WHERE id=?`, a.ID)
			}
			if _, err := f.s.Create(f.ctx, "one", a.ID, "r", "bed1", NewKey()); !errors.Is(err, ErrRight) {
				t.Fatal("stale right accepted", err)
			}
		})
	}
}

func TestBookingChangesRollBackWithMandatoryRecords(t *testing.T) {
	for _, action := range []string{"confirm", "extend", "cancel"} {
		t.Run(action, func(t *testing.T) {
			f := setup(t)
			a := f.application(t, "one")
			f.approve(t, a)
			b := f.book(t, a, "bed1")
			for _, table := range []string{"booking_operations", "booking_history", "placement_notifications", "audit_events"} {
				mustExec(t, f.db, `CREATE TRIGGER fail_change BEFORE INSERT ON `+table+` BEGIN SELECT RAISE(ABORT,'failure'); END`)
				if _, err := f.s.Change(f.ctx, "member", b.ID, action, "basis", NewKey(), b.Version, true); err == nil {
					t.Fatal("change without", table)
				}
				current := f.state(t, b.ID)
				if current.State != "pending" || current.Version != b.Version || current.ExpiresAt != b.ExpiresAt || current.Extended || count(t, f.db, `SELECT count(*) FROM inventory_beds WHERE id='bed1' AND status='reserved' AND booking_id=?`, b.ID) != 1 {
					t.Fatal("partial", action, table)
				}
				mustExec(t, f.db, `DROP TRIGGER fail_change`)
			}
		})
	}
}
func TestExpirationCannotReleaseOccupiedOrDifferentReservation(t *testing.T) {
	for _, mode := range []string{"occupied", "different-owner", "realized", "active-contract"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t)
			a := f.application(t, "one")
			f.approve(t, a)
			b := f.book(t, a, "bed1")
			f.now = time.Unix(b.ExpiresAt, 0)
			switch mode {
			case "occupied":
				mustExec(t, f.db, `UPDATE inventory_beds SET status='occupied' WHERE id='bed1'`)
			case "different-owner":
				mustExec(t, f.db, `UPDATE inventory_beds SET booking_id=NULL WHERE id='bed1'`)
			case "realized":
				mustExec(t, f.db, `UPDATE bookings SET state='realized' WHERE id=?`, b.ID)
				mustExec(t, f.db, `UPDATE inventory_beds SET status='occupied' WHERE id='bed1'`)
			case "active-contract":
				mustExec(t, f.db, `UPDATE bookings SET contract_active=1 WHERE id=?`, b.ID)
			}
			_ = f.s.ProcessDue(f.ctx)
			if f.state(t, b.ID).State == "expired" || count(t, f.db, `SELECT count(*) FROM inventory_beds WHERE id='bed1' AND status='free'`) != 0 {
				t.Fatal("released protected place")
			}
		})
	}
}
