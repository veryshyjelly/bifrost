package main

import (
	"context"
	"errors"
	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow/devicestore"
	"io"
	"testing"
)

func TestInboxLab(t *testing.T) {
	t.Setenv("BIFROST_EXPECTED_PHONE", "")
	for _, mode := range []string{"check-secondary", "listen-secondary"} {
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
