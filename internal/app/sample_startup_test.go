package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"student_dormitory/internal/modules/auth"
	"student_dormitory/internal/platform/config"
	"student_dormitory/internal/platform/database"
)

func TestStartupSampleDataIsOptInAndIdempotent(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{DatabasePath: filepath.Join(dir, "app.db"), FilesDir: filepath.Join(dir, "files"),
		AppEnv: "development", DevLoginEnabled: true, DevUsersFile: filepath.Join(dir, "dev-users.txt"),
		DevSampleUsersFile: filepath.Join(dir, "dev-users-students.json"), SessionTTL: time.Hour}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	count := func(q string) int {
		t.Helper()
		db, err := database.Open(context.Background(), cfg.DatabasePath)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var n int
		if err := db.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Without the opt-in only the five development roles exist.
	a, err := New(context.Background(), cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	a.Close()
	if count(`SELECT count(*) FROM auth_users`) != 5 || count(`SELECT count(*) FROM inventory_beds`) != 0 {
		t.Fatal("sample data created without DEV_SAMPLE_DATA")
	}
	if _, err := os.Stat(cfg.DevSampleUsersFile); !os.IsNotExist(err) {
		t.Fatal("sample credentials written without opt-in", err)
	}

	cfg.DevSampleData = true
	a, err = New(context.Background(), cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	a.Close()
	info, err := os.Stat(cfg.DevSampleUsersFile)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("sample credentials not private", err)
	}
	body, err := os.ReadFile(cfg.DevSampleUsersFile)
	if err != nil {
		t.Fatal(err)
	}
	var credentials []auth.DevelopmentCredential
	if err := json.Unmarshal(body, &credentials); err != nil || len(credentials) != 5 {
		t.Fatal("sample students", err)
	}
	if count(`SELECT count(*) FROM auth_users`) != 10 || count(`SELECT count(*) FROM inventory_beds WHERE status='free'`) != 36 {
		t.Fatal("incorrect sample dataset")
	}
	audits := count(`SELECT count(*) FROM audit_events`)

	// A restart keeps accounts, passwords, inventory and the credential file.
	a, err = New(context.Background(), cfg, log)
	if err != nil {
		t.Fatal("restart with sample data", err)
	}
	a.Close()
	again, err := os.ReadFile(cfg.DevSampleUsersFile)
	if err != nil || string(again) != string(body) {
		t.Fatal("credential file changed on restart", err)
	}
	if count(`SELECT count(*) FROM auth_users`) != 10 || count(`SELECT count(*) FROM inventory_beds`) != 36 || count(`SELECT count(*) FROM audit_events`) != audits {
		t.Fatal("restart duplicated or changed sample data")
	}

	// Production refuses the opt-in before touching the database.
	cfg.AppEnv, cfg.DevLoginEnabled = "production", false
	if _, err := New(context.Background(), cfg, log); err == nil {
		t.Fatal("sample data allowed in production")
	}
}
