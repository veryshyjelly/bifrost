package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/providers"
)

// Keep the lease monitor and authenticated listener alive during cold boot.
// Only the gateway owns reconnect policy, including operator-requested stops.
func waitForSession(ctx context.Context, id string, read func(context.Context, string) (*sdk.SessionResponse, error)) (*sdk.SessionResponse, error) {
	delay := time.Second
	var last string
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		call, done := context.WithTimeout(ctx, 15*time.Second)
		state, err := read(call, id)
		timedOut := errors.Is(call.Err(), context.DeadlineExceeded)
		done()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pause := delay
		reason := "unreachable"
		if err != nil {
			var failure *providers.Error
			if errors.As(err, &failure) {
				if !failure.Retry || failure.Status >= 200 && failure.Status < 400 {
					return nil, errors.New("OpenWA session probe refused or malformed")
				}
				pause = max(pause, failure.RetryAfter)
			} else if !timedOut {
				return nil, errors.New("OpenWA session probe failed")
			}
		} else {
			if state == nil || state.ID != id {
				return nil, errors.New("OpenWA returned a different or missing session")
			}
			switch state.Status {
			case "ready":
				return state, nil
			case "created", "initializing", "qr_ready", "authenticating", "disconnected", "action_required", "failed":
				reason = string(state.Status)
			default:
				return nil, errors.New("unknown OpenWA session status")
			}
		}
		if reason != last {
			slog.Warn("waiting for OpenWA session before dispatch", "status", reason)
			last = reason
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pause):
		}
		delay = min(delay*2, 30*time.Second)
	}
}
