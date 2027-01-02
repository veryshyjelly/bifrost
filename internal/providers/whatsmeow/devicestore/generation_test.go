package devicestore

import (
	"context"
	"errors"
	"testing"

	"github.com/veryshyjelly/bifrost/internal/postgres"
	native "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
)

func testGenerations(t *testing.T, bridge *postgres.Store, account, dsn string, fp [32]byte) {
	t.Helper()
	ctx := t.Context()
	key := [32]byte{1}
	if pin, err := CheckInbox(ctx, bridge, account, dsn, "12025550123", key); err != nil || pin != fp {
		t.Fatal("offline preflight", err)
	}
	for _, phone := range []string{"", "12025550123@lid", "12025550199"} {
		if pin, err := CheckInbox(ctx, bridge, account, dsn, phone, key); !errors.Is(err, ErrIdentity) || pin != [32]byte{} {
			t.Fatal("accepted unexpected phone", err)
		}
	}
	denied := func(context.Context, *native.Generation) error { t.Fatal("unexpected activation"); return nil }
	config := RuntimeConfig{Account: account, Session: "fixture-session", DeviceDSN: dsn, Fingerprint: fp, Key: [32]byte{2}, MaxBytes: 1024}
	never := func() { t.Fatal("capture must not start") }
	if err := CaptureSecondary(ctx, bridge, config, never); !errors.Is(err, ErrConfig) {
		t.Fatal("accepted non-lab session", err)
	}
	capture := config
	capture.Session = "secondary-lab"
	if err := CaptureSecondary(ctx, bridge, capture, never); !errors.Is(err, ErrIdentity) {
		t.Fatal("capture accepted wrong key", err)
	}
	if err := RunInbox(ctx, bridge, config, denied); !errors.Is(err, ErrIdentity) {
		t.Fatal("wrong key", err)
	}
	config.Key = key
	config.Fingerprint[0] ^= 1
	if err := RunInbox(ctx, bridge, config, denied); !errors.Is(err, ErrIdentity) {
		t.Fatal("wrong device", err)
	}
	err := ownInbox(ctx, bridge, account, dsn, fp, key, func(owned context.Context, l *postgres.RuntimeLease, load inboxLoader) error {
		var prior *Session
		for range 2 {
			s, b, err := load()
			if err != nil {
				return err
			}
			if s.Device.EventBuffer != b || prior != nil && (prior.Device == s.Device || prior.Device.EventBuffer == b) {
				t.Fatal("reused device or buffer")
			}
			prior = s
			c := sdkClient(owned, s)
			g, r, err := native.PrepareGeneration(owned, c, l, s.Check, "fixture-session", fp, 1024, nil)
			if err != nil {
				return err
			}
			if r.Self != s.Device.GetJID() || r.Store != l || r.Fingerprint != fp || r.Votes != c {
				t.Fatal("wrong receiver scope")
			}
			if _, err := g.Session(owned, "fixture-session"); err == nil {
				t.Fatal("offline client ready")
			}
			if _, err := bridge.AcquireRuntimeLease(owned, account); !errors.Is(err, postgres.ErrRuntimeHeld) {
				t.Fatal("ownership lost", err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
