//go:build !native_lab

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/veryshyjelly/bifrost/internal/config"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow/devicestore"
	"go.mau.fi/whatsmeow/types"
)

var errTransition = errors.New("retained native transition not verified")

func retainedNative(ctx context.Context, command string) error {
	if os.Getenv("BIFROST_NATIVE_TRANSITION") != "retained-account" || os.Getenv("BIFROST_LAB_DISPATCH") != "" || os.Getenv("BIFROST_SESSION_ID") == "secondary-lab" {
		return errTransition
	}
	n, err := config.LoadNativeRuntime(os.Getenv)
	if err != nil {
		return err
	}
	startup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	store, err := postgres.Open(startup, n.DatabaseURL)
	if err != nil {
		return errors.New("retained database unavailable")
	}
	defer store.Close()
	if err = verifyTransition(startup, store, n, os.Getenv("BIFROST_RETAINED_WEBHOOK_SECRET")); err != nil {
		return err
	}
	cancel()
	switch command {
	case "inspect-native":
		err := devicestore.InspectInbox(ctx, store, n.AccountID, n.DeviceURL, n.ExpectedPhone, n.EncryptionKey, func(seq int64, result string) error {
			_, err := fmt.Printf("sequence=%d result=%s\n", seq, result)
			return err
		})
		if err != nil {
			return errNativeCheckpoint
		}
		fmt.Println("native inbox inspection complete; no session started")
		return nil
	case "retire-native":
		if err := confirmRetirement(); err != nil {
			return err
		}
		if err := devicestore.RetireFailedLink(ctx, store, n.AccountID, n.DeviceURL, n.ExpectedPhone, n.EncryptionKey); err != nil {
			return errors.New("retirement not verified; inspect both stores before continuing")
		}
		fmt.Println("login 401 confirmed; failed binding archived; preserve and isolate the old device database before pairing")
		return nil
	case "pair-native":
		if err = devicestore.CheckInboxSchema(ctx, n.DeviceURL); err != nil {
			return errors.New("native inbox schema not ready")
		}
		if err = pairRetained(ctx, store, n); err != nil {
			return err
		}
		fmt.Println("fresh login verified for 30 seconds; checking saved checkpoint")
		fallthrough
	case "check-native":
		if _, err = devicestore.CheckInbox(ctx, store, n.AccountID, n.DeviceURL, n.ExpectedPhone, n.EncryptionKey); err != nil {
			return errNativeCheckpoint
		}
		fmt.Println("retained native checkpoint verified; no worker started")
		return nil
	case "run-native":
		slog.Warn("native dispatch requested; new phone history fetches unavailable; Status recovery is best effort")
		err = runNativeRuntime(ctx, store, n, unavailablePhoneHistory{}, nil)
		if err == nil || ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, errNativeCheckpoint) {
			return errNativeCheckpoint
		}
		if errors.Is(err, devicestore.ErrInboxBlocked) {
			return devicestore.ErrInboxBlocked
		}
		if reason := devicestore.StopReason(err); reason != "" {
			return errors.New("native session stopped: " + reason)
		}
		return errors.New("native runtime stopped; inspect identity, ownership and pending work")
	default:
		return errTransition
	}
}

// The original webhook credential is proof only. It must not reach native
// ingress, and neither the former gateway URL nor API key is accepted.
func verifyTransition(ctx context.Context, store *postgres.Store, n config.NativeRuntime, proof string) error {
	expected, ok := identity.PhoneID(n.ExpectedPhone)
	if !ok || len(proof) < 32 || n.WebhookSecret != "" || store.VerifyIdentity(ctx, n.AccountID, n.EncryptionKey) != nil || store.RetainedStateReady(ctx, n.AccountID) != nil {
		return errTransition
	}
	self, found, err := store.SelfIdentity(ctx, n.AccountID)
	if err != nil || !found || self != expected {
		return errTransition
	}
	saved, found, err := store.RetainedRuntimeConfiguration(ctx, n.AccountID, n.EncryptionKey)
	if err != nil || !found {
		return errTransition
	}
	if session := saved.Value("OPENWA_SESSION_ID"); session != "" && session != n.OpenWASession {
		return errTransition
	}
	c := n.Runtime
	c.WebhookSecret = proof
	if !matchesRetainedIdentity(c, saved) {
		return errTransition
	}
	return nil
}

func pairRetained(ctx context.Context, store *postgres.Store, n config.NativeRuntime) error {
	encoder, err := exec.LookPath("qrencode")
	if err != nil {
		return errors.New("qrencode required on the private operator host")
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return errors.New("private terminal required")
	}
	defer tty.Close()
	if _, err = fmt.Fprint(tty, "Stop the old bridge and gateway first. Type PAIR PRIMARY to link this account: "); err != nil {
		return errTransition
	}
	var first, second string
	if _, err = fmt.Fscanln(tty, &first, &second); err != nil || first != "PAIR" || second != "PRIMARY" {
		return errTransition
	}
	if _, err = fmt.Fprint(tty, "\x1b[?1049h"); err != nil {
		return errTransition
	}
	defer fmt.Fprint(tty, "\x1b[2J\x1b[H\x1b[?1049l")
	show := func(ctx context.Context, code string) error {
		cmd := exec.CommandContext(ctx, encoder, "-t", "ANSIUTF8", "-o", "-")
		cmd.Env = []string{"PATH=/usr/bin:/bin"}
		cmd.Stdin = strings.NewReader(code)
		frame, err := cmd.Output()
		if err != nil || len(frame) == 0 || ctx.Err() != nil {
			return devicestore.ErrPair
		}
		_, err = fmt.Fprintf(tty, "\x1b[2J\x1b[H%s", frame)
		return err
	}
	ready := func() {
		fmt.Fprint(tty, "\x1b[2J\x1b[HAuthenticated. Observing encrypted inbox for 30 seconds; no dispatch. Keep this terminal open.\n")
	}
	if err = devicestore.PairAndListen(ctx, store, n.AccountID, n.DeviceURL, types.NewJID(n.ExpectedPhone, types.DefaultUserServer), n.EncryptionKey, show, ready); err != nil {
		if reason := devicestore.StopReason(err); reason != "" {
			return errors.New("fresh login stopped: " + reason + "; inspect both stores")
		}
		return devicestore.ErrPair
	}
	return nil
}

func confirmRetirement() error {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return errTransition
	}
	defer tty.Close()
	if _, err = fmt.Fprint(tty, "Stop all writers and verify the failed device is absent on the phone. Type RETIRE FAILED PRIMARY to probe and retire only a rejected first link: "); err != nil {
		return errTransition
	}
	var a, b, c string
	if _, err = fmt.Fscanln(tty, &a, &b, &c); err != nil || a != "RETIRE" || b != "FAILED" || c != "PRIMARY" {
		return errTransition
	}
	return nil
}
