//go:build native_lab

package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/config"
	"github.com/veryshyjelly/bifrost/internal/history"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow/demand"
	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow/devicestore"
)

// The SDK requests predecessors only. Until a phone-supplied newest row can
// be verified, fail the authorized read without holding live delivery or
// substituting local content. Previously frozen deliveries do not call this.
type unavailablePhoneHistory struct{}

func (unavailablePhoneHistory) History(context.Context, history.Request) ([]sdk.ChatHistoryMessage, error) {
	return nil, demand.ErrIncomplete
}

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
