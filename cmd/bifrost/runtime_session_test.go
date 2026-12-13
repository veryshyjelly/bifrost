package main

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/providers"
)

func TestWaitForSessionColdBoot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		calls := 0
		state, err := waitForSession(t.Context(), "saved", func(ctx context.Context, id string) (*sdk.SessionResponse, error) {
			calls++
			if id != "saved" {
				t.Fatal("changed session")
			}
			switch calls {
			case 1:
				return nil, &providers.Error{Status: 503, Retry: true}
			case 2:
				return nil, &providers.Error{Status: 429, Retry: true, RetryAfter: time.Minute}
			case 3:
				<-ctx.Done()
				return nil, ctx.Err()
			case 27:
				return &sdk.SessionResponse{ID: id, Status: "ready"}, nil
			}
			return &sdk.SessionResponse{ID: id, Status: "disconnected"}, nil
		})
		if err != nil || state == nil || state.Status != "ready" || time.Since(start) != (1+60+15+4+8+16+21*30)*time.Second {
			t.Fatalf("calls=%d elapsed=%s err=%v", calls, time.Since(start), err)
		}
	})
}

func TestWaitForSessionRejectsInvalidProbe(t *testing.T) {
	for _, tc := range []struct {
		state *sdk.SessionResponse
		err   error
	}{
		{nil, &providers.Error{Status: 401}}, {nil, &providers.Error{Status: 404}}, {nil, providers.InvalidResponse("openwa", false)},
		{nil, nil}, {&sdk.SessionResponse{ID: "other", Status: "ready"}, nil}, {&sdk.SessionResponse{ID: "saved", Status: "invalid"}, nil},
	} {
		called := false
		_, err := waitForSession(t.Context(), "saved", func(context.Context, string) (*sdk.SessionResponse, error) {
			if called {
				t.Fatal("retried invalid probe")
			}
			called = true
			return tc.state, tc.err
		})
		if err == nil {
			t.Fatal("accepted invalid probe")
		}
	}
}

func TestWaitForSessionCancelledDuringBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := waitForSession(ctx, "saved", func(context.Context, string) (*sdk.SessionResponse, error) {
				return &sdk.SessionResponse{ID: "saved", Status: "qr_ready"}, nil
			})
			done <- err
		}()
		synctest.Wait()
		start := time.Now()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || time.Since(start) != 0 {
			t.Fatalf("late or missing cancellation: %v", err)
		}
	})
}
