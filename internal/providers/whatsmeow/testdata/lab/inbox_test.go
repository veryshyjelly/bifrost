package main

import (
	"context"
	"errors"
	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow/devicestore"
	"io"
	"strings"
	"testing"
)

func TestInboxLab(t *testing.T) {
	t.Setenv("BIFROST_EXPECTED_PHONE", "")
	for _, mode := range []string{"check-secondary", "listen-secondary", "pair-listen-secondary", "capture-secondary"} {
		if got := run(t.Context(), []string{"socket", mode}, nil, io.Discard, io.Discard); got != usage {
			t.Fatal(got)
		}
		if got := run(t.Context(), []string{mode}, nil, io.Discard, io.Discard); got != "isolated-secondary-settings-required" {
			t.Fatal(got)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if inboxOutcome(ctx, true, ctx.Err()) != "observed" || inboxOutcome(ctx, false, ctx.Err()) == "observed" {
		t.Fatal("incorrect connection evidence")
	}
	for _, err := range []error{devicestore.ErrLease, devicestore.ErrInboxBlocked} {
		if inboxOutcome(ctx, true, errors.Join(err, ctx.Err())) == "observed" {
			t.Fatal("masked failure")
		}
	}
}

func TestCombinedConfirmation(t *testing.T) {
	for _, line := range []string{"PAIR SECONDARY", "LISTEN SECONDARY INBOX", "PAIR AND LISTEN SECONDARY", "CAPTURE SECONDARY INBOX"} {
		if authorized("capture-secondary", strings.NewReader(line+"\n"), io.Discard) != (line == "CAPTURE SECONDARY INBOX") {
			t.Fatal("capture confirmation overlap")
		}
		if authorized("pair-listen-secondary", strings.NewReader(line+"\n"), io.Discard) != (line == "PAIR AND LISTEN SECONDARY") {
			t.Fatal("incorrect consent")
		}
	}
}
