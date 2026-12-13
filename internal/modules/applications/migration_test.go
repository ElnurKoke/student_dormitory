package applications

import (
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"

	"student_dormitory/internal/platform/database"
	"student_dormitory/migrations"
)

func TestUpgradeExistingSubmittedApplication(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "old.db")+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	old := fstest.MapFS{}
	names, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if name >= "000009" {
			continue
		}
		body, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		old[name] = &fstest.MapFile{Data: body}
	}
	if err := database.Migrate(ctx, db, old); err != nil {
		t.Fatal(err)
	}
	f := fields(valid(), Fields{}, "2026-11-15T00:00:00Z")
	body, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO auth_users(id,display_name) VALUES ('legacy','Legacy')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO applications(id,user_id,status,fields_json,version,submit_key,submitted_version,submitted_at,consent_version,consent_accepted_at,created_at) VALUES ('old','legacy','submitted',?,3,'legacy-key',2,'2026-11-15T01:00:00Z','test-v1','2026-11-15T01:00:00Z','2026-11-15T00:00:00Z')`, string(body)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO application_registrations(application_id) VALUES ('old')`); err != nil {
		t.Fatal(err)
	}
	if err := database.Migrate(ctx, db, migrations.FS); err != nil {
		t.Fatal(err)
	}
	if err := database.Migrate(ctx, db, migrations.FS); err != nil {
		t.Fatal("second migration", err)
	}
	r := NewRepository(db)
	a, err := r.Get(ctx, "legacy", "old")
	if err != nil || a.Registration != 1 || a.Fields != f || a.ReviewerID != "" || a.Version != 3 || a.SubmittedAt != "2026-11-15T01:00:00Z" {
		t.Fatal("existing application changed", a, err)
	}
	key, consent, err := r.Submission(ctx, "old", 2)
	if err != nil || key != "legacy-key" || consent != ConsentVersion {
		t.Fatal("old replay metadata lost", err)
	}
	notifications, err := r.Notifications(ctx, "legacy")
	if err != nil || len(notifications) != 1 || notifications[0].Kind != "registered" {
		t.Fatal("upgrade notifications", notifications, err)
	}
}

func TestPlacementUpgradePreservesLegacyDuplicatesAndBedHistory(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "legacy.db")+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	old := fstest.MapFS{}
	names, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if name >= "000012" {
			continue
		}
		body, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		old[name] = &fstest.MapFile{Data: body}
	}
	if err := database.Migrate(ctx, db, old); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`INSERT INTO auth_users(id,display_name) VALUES ('student','Student')`, `INSERT INTO applications(id,user_id,status,fields_json,version,submit_key,created_at) VALUES ('first','student','draft','{}',1,'first-key','2026-09-01T00:00:00Z'),('duplicate','student','draft','{}',1,'second-key','2026-09-02T00:00:00Z')`,
		`INSERT INTO inventory_dormitories(id,name,address,operator,use_basis,contacts) VALUES ('d','Dorm','Address','Owner','basis','contact')`,
		`INSERT INTO inventory_buildings(id,dormitory_id,name) VALUES ('b','d','B')`,
		`INSERT INTO inventory_floors(id,building_id,number) VALUES ('f','b','1')`,
		`INSERT INTO inventory_rooms(id,floor_id,number,capacity,area_hundredths,equipment,sanitary,accessible,price_minor,currency,price_period) VALUES ('r','f','101',1,2000,'bed','shower',0,100,'KZT','month')`,
		`INSERT INTO inventory_beds(id,room_id,number) VALUES ('bed','r','1')`,
		`INSERT INTO inventory_bed_history(bed_id,version,action,new_status,basis,actor_id) VALUES ('bed',1,'created','free','Initial entry','student')`} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := database.Migrate(ctx, db, migrations.FS); err != nil {
			t.Fatal(err)
		}
	}
	r := NewRepository(db)
	list, err := r.List(ctx, "student")
	if err != nil || len(list) != 2 {
		t.Fatal("lost legacy data", err)
	}
	for _, a := range list {
		if a.AcademicYear != 2026 || a.ProcessOpen != (a.ID == "first") || a.Status != Draft || a.Version != 1 {
			t.Fatal("invalid backfill", a)
		}
	}
	var actor, basis string
	if err := db.QueryRowContext(ctx, `SELECT actor_id,basis FROM inventory_bed_history WHERE bed_id='bed' AND version=1`).Scan(&actor, &basis); err != nil || actor != "student" || basis != "Initial entry" {
		t.Fatal("history lost", err)
	}
	rows, err := db.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("broken foreign key after migration")
	}
}
