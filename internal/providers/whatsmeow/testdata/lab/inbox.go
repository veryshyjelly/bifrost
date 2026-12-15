package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/veryshyjelly/bifrost/internal/postgres"
	native "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow/devicestore"
)

// The lab may admit durable jobs, but it must never claim or dispatch them.
func secondaryInbox(parent context.Context, mode string, out io.Writer) string {
	account, dsn, device, phone := os.Getenv("BIFROST_ACCOUNT_ID"), os.Getenv("DATABASE_URL"), os.Getenv("BIFROST_DEVICE_DATABASE_URL"), os.Getenv("BIFROST_EXPECTED_PHONE")
	key, err := hex.DecodeString(os.Getenv("BRIDGE_ENCRYPTION_KEY"))
	if err != nil || len(key) != 32 || [32]byte(key) == [32]byte{} || account == "" || dsn == "" || device == "" || phone == "" || os.Getenv("OPENWA_API_KEY") != "" || os.Getenv("TELEGRAM_MASTER_TOKEN") != "" {
		return "isolated-secondary-settings-required"
	}
	var tty *os.File
	if mode == "capture-secondary" || mode == "listen-secondary" || mode == "pair-listen-secondary" {
		tty, err = os.OpenFile("/dev/tty", os.O_RDWR, 0)
		if err != nil {
			return "private-terminal-required"
		}
		defer tty.Close()
		if !authorized(mode, tty, tty) {
			return "not-authorized"
		}
	} else if mode != "check-secondary" {
		return usage
	}
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	startup, done := context.WithTimeout(ctx, 45*time.Second)
	defer done()
	bridge, err := postgres.Open(startup, dsn)
	if err != nil {
		return "bridge-unavailable"
	}
	defer bridge.Close()
	if mode == "pair-listen-secondary" {
		encoder, err := exec.LookPath("qrencode")
		if err != nil {
			return "qrencode-required"
		}
		if bridge.VerifyIdentity(startup, account, [32]byte(key)) != nil {
			return "bridge-identity-not-verified"
		}
		if result := linkSecondary(ctx, bridge, account, device, phone, encoder, tty); result != "verified" {
			return result
		}
		fmt.Fprintln(out, "pairing checkpoint saved; verifying fresh connection")
	}
	fp, err := devicestore.CheckInbox(ctx, bridge, account, device, phone, [32]byte(key))
	done()
	if err != nil {
		return "secondary-checkpoint-not-verified"
	}
	if mode == "check-secondary" {
		return "verified"
	}
	c := devicestore.RuntimeConfig{Account: account, Session: "secondary-lab", DeviceDSN: device, Key: [32]byte(key), Fingerprint: fp, MaxBytes: 100 << 20}
	observed := false
	if mode == "capture-secondary" {
		capture, finish := context.WithTimeout(ctx, 90*time.Second)
		defer finish()
		err = devicestore.CaptureSecondary(capture, bridge, c, func() {
			observed = true
			fmt.Fprintln(out, "authenticated; encrypted capture only; no handoff or dispatch; stops within 90 seconds")
		})
		return inboxOutcome(capture, observed, err)
	}
	err = devicestore.RunInbox(ctx, bridge, c, func(active context.Context, g *native.Generation) error {
		if _, err := g.Session(active, c.Session); err != nil {
			return err
		}
		observed = true
		fmt.Fprintln(out, "authenticated; inbox active; no dispatch")
		<-active.Done()
		return nil
	})
	return inboxOutcome(ctx, observed, err)
}

func inboxOutcome(ctx context.Context, observed bool, err error) string {
	switch {
	case errors.Is(err, devicestore.ErrInboxBlocked):
		return "inbox-blocked-retained-for-review"
	case errors.Is(err, devicestore.ErrLease):
		return "ownership-lost"
	case errors.Is(err, devicestore.ErrSessionStopped):
		if reason := devicestore.StopReason(err); reason != "" {
			return "secondary-session-" + reason
		}
		return "secondary-session-stopped"
	case errors.Is(err, devicestore.ErrIdentity):
		return "secondary-identity-mismatch"
	case errors.Is(err, devicestore.ErrAccess):
		return "secondary-store-unavailable"
	case errors.Is(err, devicestore.ErrSchema):
		return "secondary-schema-mismatch"
	case errors.Is(err, devicestore.ErrEvidence):
		return "secondary-inbox-evidence-invalid"
	case errors.Is(err, postgres.ErrRuntimeHeld):
		return "secondary-runtime-already-active"
	case observed && ctx.Err() != nil && errors.Is(err, ctx.Err()):
		return "observed"
	default:
		return "secondary-listener-stopped-inspect-stores"
	}
}
