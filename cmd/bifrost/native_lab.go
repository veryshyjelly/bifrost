//go:build native_lab

package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	"github.com/veryshyjelly/bifrost/internal/config"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow/devicestore"
)

func runNativeLab(ctx context.Context) error {
	if os.Getenv("BIFROST_SESSION_ID") != "secondary-lab" || os.Getenv("BIFROST_LAB_DISPATCH") != "secondary-only" {
		return errors.New("explicit secondary lab dispatch required")
	}
	n, err := config.LoadNativeRuntime(os.Getenv)
	if err != nil {
		return err
	}
	startup, cancel := context.WithTimeout(ctx, 15*time.Second)
	store, err := postgres.Open(startup, n.DatabaseURL)
	cancel()
	if err != nil {
		return errors.New("secondary bridge database unavailable")
	}
	defer store.Close()
	if err := validateRuntimeIdentity(ctx, store, n.Runtime); err != nil {
		return err
	}
	slog.Warn("secondary lab dispatch requested; phone history unavailable; Status recovery is best effort")
	err = runNativeRuntime(ctx, store, n, unavailablePhoneHistory{}, nil)
	if err == nil || ctx.Err() != nil {
		return nil
	}
	if errors.Is(err, errNativeCheckpoint) {
		return errNativeCheckpoint
	}
	if reason := devicestore.StopReason(err); reason != "" {
		return errors.New("secondary session stopped: " + reason)
	}
	if errors.Is(err, devicestore.ErrInboxBlocked) {
		return devicestore.ErrInboxBlocked
	}
	return errors.New("secondary runtime stopped; check paired identity, ownership and pending work")
}

func retainedNative(context.Context, string) error {
	return errors.New("retained account commands are disabled in lab builds")
}
