package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"student_dormitory/internal/app"
	"student_dormitory/internal/modules/auth"
	"student_dormitory/internal/modules/inventory"
	"student_dormitory/internal/platform/config"
	"student_dormitory/internal/platform/files"
	"student_dormitory/internal/platform/requestid"
)

func runSample(output string) (summary inventory.SampleSummary, err error) {
	cfg, err := config.Load()
	if err != nil {
		return summary, err
	}
	if cfg.AppEnv != "development" || !cfg.DevLoginEnabled {
		return summary, auth.ErrUnavailable
	}
	application, err := app.New(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		return summary, err
	}
	defer func() { err = errors.Join(err, application.Close()) }()
	return application.SeedSampleFund(requestid.WithID(context.Background(), requestid.New()), func(credentials []auth.DevelopmentCredential) (func() error, error) {
		body, err := json.MarshalIndent(credentials, "", "  ")
		if err != nil {
			return nil, err
		}
		return files.CreatePrivate(output, append(body, '\n'))
	})
}
