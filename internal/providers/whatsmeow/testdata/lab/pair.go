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
	"strings"
	"syscall"
	"time"

	"github.com/veryshyjelly/bifrost/internal/postgres"
	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow/devicestore"
	"go.mau.fi/whatsmeow/types"
)

// Never use stdin/stdout or pod logs for confirmation or QR presentation.
func pairSecondary(parent context.Context) string {
	account, dsn, device, phone := os.Getenv("BIFROST_ACCOUNT_ID"), os.Getenv("DATABASE_URL"), os.Getenv("BIFROST_DEVICE_DATABASE_URL"), os.Getenv("BIFROST_EXPECTED_PHONE")
	key, err := hex.DecodeString(os.Getenv("BRIDGE_ENCRYPTION_KEY"))
	if err != nil || len(key) != 32 || account == "" || dsn == "" || device == "" || phone == "" {
		return "private-pairing-settings-required"
	}
	encoder, err := exec.LookPath("qrencode")
	if err != nil {
		return "qrencode-required"
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return "private-terminal-required"
	}
	defer tty.Close()
	if !authorized("pair-secondary", tty, tty) {
		return "not-authorized"
	}
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	bridge, err := postgres.Open(ctx, dsn)
	if err != nil {
		return "bridge-unavailable"
	}
	defer bridge.Close()
	if bridge.VerifyIdentity(ctx, account, [32]byte(key)) != nil {
		return "bridge-identity-not-verified"
	}
	return linkSecondary(ctx, bridge, account, device, phone, encoder, tty)
}

func linkSecondary(ctx context.Context, bridge *postgres.Store, account, device, phone, encoder string, tty io.Writer) string {
	var err error
	// Use the alternate screen and clear each superseded code.
	if _, err = fmt.Fprint(tty, "\x1b[?1049h"); err != nil {
		return "private-terminal-required"
	}
	defer fmt.Fprint(tty, "\x1b[2J\x1b[H\x1b[?1049l")
	if err = devicestore.Pair(ctx, bridge, account, device, types.NewJID(phone, types.DefaultUserServer), terminalQR(encoder, tty)); err != nil {
		if errors.Is(err, devicestore.ErrIdentity) {
			return "pairing-refused-check-existing-binding-or-phone"
		}
		return "pairing-unconfirmed-inspect-both-stores"
	}
	return "verified"
}

func terminalQR(encoder string, tty io.Writer) devicestore.PresentQR {
	return func(ctx context.Context, code string) error {
		if code == "" || ctx.Err() != nil {
			return devicestore.ErrPair
		}
		cmd := exec.CommandContext(ctx, encoder, "-t", "ANSIUTF8", "-o", "-")
		cmd.Env = []string{"PATH=/usr/bin:/bin"}
		cmd.Stdin = strings.NewReader(code)
		frame, err := cmd.Output()
		if err != nil || len(frame) == 0 || ctx.Err() != nil {
			return devicestore.ErrPair
		}
		if _, err = fmt.Fprintf(tty, "\x1b[2J\x1b[H%s", frame); err != nil {
			return devicestore.ErrPair
		}
		return nil
	}
}
