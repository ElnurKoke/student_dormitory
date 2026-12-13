package app

import (
	"context"
	"path/filepath"
	"student_dormitory/internal/modules/audit"
	"student_dormitory/internal/modules/auth"
	"student_dormitory/internal/modules/inventory"
	"student_dormitory/internal/platform/files"
)

// SeedDemo only assembles the real module services for the explicit demo command.
// It is never called by New or by the server startup path.
func (a *App) SeedDemo(ctx context.Context) (inventory.DemoManifest, error) {
	cfg := a.config
	if cfg.AppEnv != "development" || !cfg.DevLoginEnabled {
		return inventory.DemoManifest{}, auth.ErrUnavailable
	}
	permissions := auth.NewService(auth.NewRepository(a.db), audit.NewRecorder(a.db), auth.Options{DevelopmentLogin: true, SessionTTL: cfg.SessionTTL})
	writer, commandant, err := permissions.DevelopmentActorIDs(ctx)
	if err != nil {
		return inventory.DemoManifest{}, err
	}
	store, err := files.NewLocal(filepath.Join(cfg.FilesDir, "photos"))
	if err != nil {
		return inventory.DemoManifest{}, err
	}
	service := inventory.NewService(inventory.NewRepository(a.db), permissions, audit.NewRecorder(a.db))
	photos := inventory.NewPhotoService(inventory.NewRepository(a.db), permissions, audit.NewRecorder(a.db), store)
	return inventory.NewDemoSeeder(service, photos).Seed(ctx, writer, commandant)
}

// SeedSampleFund assembles the real services for cmd/dev-users -sample-data.
func (a *App) SeedSampleFund(ctx context.Context, write func([]auth.DevelopmentCredential) (func() error, error)) (inventory.SampleSummary, error) {
	cfg := a.config
	if cfg.AppEnv != "development" || !cfg.DevLoginEnabled {
		return inventory.SampleSummary{}, auth.ErrUnavailable
	}
	recorder := audit.NewRecorder(a.db)
	identity := auth.NewService(auth.NewRepository(a.db), recorder, auth.Options{DevelopmentLogin: true, SessionTTL: cfg.SessionTTL})
	if err := identity.ProvisionSampleStudents(ctx, inventory.SampleDormitoryIDs(), write); err != nil {
		return inventory.SampleSummary{}, err
	}
	writer, _, err := identity.DevelopmentActorIDs(ctx)
	if err != nil {
		return inventory.SampleSummary{}, err
	}
	return inventory.NewService(inventory.NewRepository(a.db), identity, recorder).SeedSampleFund(ctx, writer)
}
