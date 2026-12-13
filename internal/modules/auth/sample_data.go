package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"student_dormitory/internal/modules/audit"
)

// ProvisionSampleStudents adds only the explicitly named development students.
// Existing identities, roles and credentials are preserved. The callback writes
// only newly generated credentials and returns cleanup for a failed commit.
func (s *Service) ProvisionSampleStudents(ctx context.Context, dormitories []string, write func([]DevelopmentCredential) (func() error, error)) error {
	if !s.options.DevelopmentLogin {
		return ErrUnavailable
	}
	if write == nil {
		return errors.New("credential output required")
	}
	var cleanup func() error
	unchanged := errors.New("sample accounts unchanged")
	err := s.audit.RecordChange(ctx, func(ctx context.Context, tx *sql.Tx) (audit.Event, error) {
		r := s.repo.WithTx(tx)
		var credentials []DevelopmentCredential
		changed := false
		for i := 1; i <= 5; i++ {
			login := fmt.Sprintf("dev_student_%02d", i)
			exists, err := r.developmentIdentityExists(ctx, login)
			if err != nil {
				return audit.Event{}, err
			}
			if exists {
				continue
			}
			c := DevelopmentCredential{UserID: randomToken(), Login: login, Password: randomToken(), Role: "student"}
			hash, err := hashPassword(c.Password)
			if err != nil {
				return audit.Event{}, err
			}
			if err := r.createDevelopmentUser(ctx, User{ID: c.UserID, DisplayName: fmt.Sprintf("Тестовый студент %02d", i)}, c.Login, hash, c.Role, nil); err != nil {
				return audit.Event{}, err
			}
			credentials = append(credentials, c)
			changed = true
		}
		for _, login := range []string{"dev_registry_staff", "dev_commandant", "dev_administration"} {
			user, err := r.userByIdentity(ctx, Identity{Provider: "development", Subject: login})
			if err != nil {
				return audit.Event{}, err
			}
			for _, dormitory := range dormitories {
				added, err := r.addDevelopmentScope(ctx, user.ID, dormitory)
				if err != nil {
					return audit.Event{}, err
				}
				changed = changed || added
			}
		}
		if !changed {
			return audit.Event{}, unchanged
		}
		if len(credentials) > 0 {
			var err error
			cleanup, err = write(credentials)
			if err != nil {
				return audit.Event{}, err
			}
		}
		return audit.Event{ActorID: "system:dev-users", Action: "auth.sample_students.created", ObjectType: "auth_user_batch", ObjectID: "sample-students-v1", Result: "success"}, nil
	})
	if err != nil && cleanup != nil {
		err = errors.Join(err, cleanup())
	}
	if errors.Is(err, unchanged) {
		return nil
	}
	return err
}
