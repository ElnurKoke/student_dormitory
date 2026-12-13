package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"student_dormitory/internal/app"
	"student_dormitory/internal/modules/auth"
	"student_dormitory/internal/platform/config"
	"student_dormitory/internal/platform/database"
	"testing"
)

func sampleEnvironment(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "sample.db")
	t.Setenv("APP_ENV", "development")
	t.Setenv("DEV_LOGIN_ENABLED", "true")
	t.Setenv("DATABASE_PATH", dbPath)
	t.Setenv("FILES_DIR", filepath.Join(dir, "files"))
	t.Setenv("DEV_USERS_FILE", filepath.Join(dir, "dev-users.txt"))
	return dbPath, filepath.Join(dir, "dev-users-sample.json")
}
func sampleCount(t *testing.T, db *sql.DB, q string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(context.Background(), q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
func TestSampleDataCommandPreservesAccountsAndInventoryOnRepeat(t *testing.T) {
	path, output := sampleEnvironment(t)
	summary, err := runSample(output)
	if err != nil || summary.Dormitories != 3 || summary.Rooms != 12 || summary.Beds != 36 {
		t.Fatal(summary, err)
	}
	info, err := os.Stat(output)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("credentials not private", err)
	}
	body, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	var credentials []auth.DevelopmentCredential
	if err := json.Unmarshal(body, &credentials); err != nil || len(credentials) != 5 {
		t.Fatal("students", err)
	}
	for _, c := range credentials {
		if c.Role != "student" || len(c.Password) < 32 {
			t.Fatal("invalid credential")
		}
	}
	db, err := database.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if sampleCount(t, db, `SELECT count(*) FROM auth_users`) != 10 || sampleCount(t, db, `SELECT count(*) FROM inventory_beds WHERE status='free'`) != 36 {
		t.Fatal("incorrect dataset")
	}
	var oldHash, bedID string
	if err := db.QueryRow(`SELECT password_hash FROM auth_dev_credentials WHERE subject='dev_student_01'`).Scan(&oldHash); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT id FROM inventory_beds LIMIT 1`).Scan(&bedID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE inventory_beds SET status='maintenance' WHERE id=?`, bedID); err != nil {
		t.Fatal(err)
	}
	auditCount := sampleCount(t, db, `SELECT count(*) FROM audit_events`)
	db.Close()
	if _, err := runSample(output); err != nil {
		t.Fatal("repeat", err)
	}
	db, err = database.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var hash, status string
	if err := db.QueryRow(`SELECT password_hash FROM auth_dev_credentials WHERE subject='dev_student_01'`).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT status FROM inventory_beds WHERE id=?`, bedID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if hash != oldHash || status != "maintenance" || sampleCount(t, db, `SELECT count(*) FROM auth_users`) != 10 || sampleCount(t, db, `SELECT count(*) FROM inventory_beds`) != 36 || sampleCount(t, db, `SELECT count(*) FROM audit_events`) != auditCount {
		t.Fatal("repeat reset data or duplicated changes")
	}

	if sampleCount(t, db, `SELECT count(*) FROM auth_user_dormitories WHERE dormitory_id LIKE 'dev-test-dorm-%'`) != 9 {
		t.Fatal("staff scopes missing")
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	server, err := app.New(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal("restart with added students", err)
	}
	server.Close()
}
func TestSampleDataRefusesProductionAndRollsBackCredentialFailure(t *testing.T) {
	path, output := sampleEnvironment(t)
	if err := os.WriteFile(output, []byte("preserve existing file"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := runSample(output); err == nil {
		t.Fatal("overwrote output")
	}
	db, err := database.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if sampleCount(t, db, `SELECT count(*) FROM auth_users`) != 5 || sampleCount(t, db, `SELECT count(*) FROM auth_user_dormitories WHERE dormitory_id LIKE 'dev-test-dorm-%'`) != 0 {
		t.Fatal("partial account provisioning")
	}
	db.Close()
	t.Setenv("APP_ENV", "production")
	t.Setenv("DEV_LOGIN_ENABLED", "false")
	if _, err := runSample(filepath.Join(filepath.Dir(output), "production.json")); err == nil {
		t.Fatal("production sample data accepted")
	}
}
