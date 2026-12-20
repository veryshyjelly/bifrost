package devicestore

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

// Called only inside TestIsolatedDeviceStore's private PostgreSQL cluster.
func testSession(t *testing.T, admin *pgx.Conn, bridgeDSN, deviceDSN string) {
	ctx := t.Context()
	bridge, err := postgres.Open(ctx, bridgeDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	if err = bridge.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const account = "fixture-account"
	if bridge.VerifyIdentity(ctx, account, [32]byte{2}) == nil {
		t.Fatal("accepted empty account")
	}
	if _, err = bridge.InitializeIdentity(ctx, account, [32]byte{1}); err != nil {
		t.Fatal(err)
	}
	if bridge.VerifyIdentity(ctx, account, [32]byte{1}) != nil || bridge.VerifyIdentity(ctx, account, [32]byte{2}) != postgres.ErrEncryptionKey || bridge.VerifyIdentity(ctx, "other", [32]byte{1}) != postgres.ErrIdentityConflict {
		t.Fatal("incorrect identity verification")
	}
	denied := func(context.Context, *Session) error { t.Fatal("unexpected session"); return nil }
	if err = WithSession(ctx, bridge, account, deviceDSN, [32]byte{1}, denied); !errors.Is(err, ErrIdentity) {
		t.Fatal("unexpected empty device outcome", err)
	}
	id := types.NewADJID("12025550123", 0, 1)
	phone := id.ToNonAD()
	never := func(context.Context, *store.Device, func(types.JID) bool) error {
		t.Fatal("unexpected pairing")
		return nil
	}
	if err := pair(ctx, bridge, account, deviceDSN, types.NewJID(phone.User, types.HiddenUserServer), never); !errors.Is(err, ErrIdentity) {
		t.Fatal("accepted LID as phone")
	}
	if err := pair(ctx, bridge, account, deviceDSN, phone, func(ctx context.Context, d *store.Device, allow func(types.JID) bool) error {
		if allow(types.NewADJID("12025550199", 0, 1)) || allow(phone) {
			t.Fatal("accepted foreign or unassigned device")
		}
		return errors.New("private pairing failure")
	}); err != ErrPair {
		t.Fatal("did not sanitize pairing error")
	}
	if err := pair(ctx, bridge, account, deviceDSN, phone, func(ctx context.Context, d *store.Device, allow func(types.JID) bool) error { d.ID = &id; return nil }); err != ErrPair {
		t.Fatal("accepted success without stored device")
	}
	if _, err := bridge.Enqueue(ctx, delivery.Event{AccountID: account, Kind: "self", Stream: "self", Dedup: "self", Payload: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	job, err := bridge.Claim(ctx, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := bridge.SaveSelfIdentity(ctx, job, phone.User+"@c.us"); err != nil {
		t.Fatal(err)
	}
	if err := pair(ctx, bridge, account, deviceDSN, types.NewJID("12025550199", types.DefaultUserServer), never); !errors.Is(err, ErrIdentity) {
		t.Fatal("accepted a phone different from the retained identity", err)
	}
	var expected [32]byte
	after := listenAfterPair(account, phone, [32]byte{1}, func() { t.Fatal("ready before login") }, func(active context.Context, s *Session, b *Inbox, _ Online) error {
		if s.Device.EventBuffer != b || s.Check() != nil || Fingerprint(s.Device) != expected {
			t.Fatal("fresh inbox not bound")
		}
		if _, err := bridge.AcquireRuntimeLease(active, account); !errors.Is(err, postgres.ErrRuntimeHeld) {
			t.Fatal("lost bridge lease")
		}
		if err := Check(active, deviceDSN); !errors.Is(err, ErrAccess) {
			t.Fatal("lost device lease")
		}
		return &sessionStop{reason: "logged-out", login401: true}
	})
	if err := pairThen(ctx, bridge, account, deviceDSN, phone, func(ctx context.Context, d *store.Device, allow func(types.JID) bool) error {
		if !allow(id) {
			t.Fatal("expected verified phone")
		}
		d.ID = &id
		d.Account = &waAdv.ADVSignedDeviceIdentity{Details: []byte("fixture"), AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64)}
		expected = Fingerprint(d)
		if err := d.Save(ctx); err != nil {
			return err
		}
		if !errors.Is(d.Delete(ctx), ErrIdentity) {
			t.Fatal("new key material not protected")
		}
		return nil
	}, after); StopReason(err) != "logged-out" {
		t.Fatal("reported success or lost login failure", err)
	}
	if err := pair(ctx, bridge, account, deviceDSN, phone, never); !errors.Is(err, ErrIdentity) {
		t.Fatal("re-paired bound device")
	}
	lease, err := bridge.AcquireRuntimeLease(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	if saved, err := lease.DeviceFingerprint(ctx); err != nil || saved != expected {
		t.Fatal("checkpoint not retained", err)
	}
	if err := lease.BindDevice(ctx, [32]byte{2}); !errors.Is(err, postgres.ErrDeviceBinding) {
		t.Fatal("replaced existing checkpoint")
	}
	if err := lease.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := lease.BindDevice(ctx, expected); !errors.Is(err, postgres.ErrRuntimeLeaseLost) {
		t.Fatal("retired lease changed checkpoint")
	}
	wrong := expected
	wrong[0] ^= 1
	if err = WithSession(ctx, bridge, account, deviceDSN, wrong, denied); !errors.Is(err, ErrIdentity) {
		t.Fatal("accepted wrong key", err)
	}
	if err = WithSession(ctx, bridge, "other", deviceDSN, expected, denied); err == nil {
		t.Fatal("accepted wrong account")
	}
	stopCtx, stop := context.WithCancel(ctx)
	defer stop()
	err = WithSession(stopCtx, bridge, account, deviceDSN, expected, func(owned context.Context, s *Session) error {
		stop()
		<-owned.Done()
		if !errors.Is(s.Check(), context.Canceled) {
			t.Fatal("shutdown admitted work")
		}
		if err := WithSession(ctx, bridge, account, deviceDSN, expected, denied); !errors.Is(err, postgres.ErrRuntimeHeld) {
			t.Fatal("bridge released before drain", err)
		}
		if err := Check(ctx, deviceDSN); !errors.Is(err, ErrAccess) {
			t.Fatal("device released before drain", err)
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal("shutdown not reported", err)
	}
	var retired *Session
	for _, target := range []string{"bifrost_device", "fixture_bridge"} {
		err = WithSession(ctx, bridge, account, deviceDSN, expected, func(owned context.Context, s *Session) error {
			if s.Device.GetJID() != id || s.Check() != nil {
				t.Fatal("invalid device")
			}
			if err := WithSession(ctx, bridge, account, deviceDSN, expected, denied); !errors.Is(err, postgres.ErrRuntimeHeld) {
				t.Fatal("second account writer", err)
			}
			if err := Check(ctx, deviceDSN); !errors.Is(err, ErrAccess) {
				t.Fatal("second device writer", err)
			}
			retired = s
			// Kill only the backend holding the relevant advisory lock in the fixture.
			var stopped bool
			if err := admin.QueryRow(ctx, `SELECT pg_terminate_backend(a.pid) FROM pg_stat_activity a JOIN pg_locks l ON l.pid=a.pid WHERE a.datname=$1 AND l.locktype='advisory' AND l.granted`, target).Scan(&stopped); err != nil || !stopped {
				t.Fatal("cannot interrupt fixture session", err)
			}
			select {
			case <-owned.Done():
			case <-time.After(6 * time.Second):
				t.Fatal("ownership loss did not cancel session")
			}
			if !errors.Is(s.Check(), ErrLease) {
				t.Fatal("stale session accepted")
			}
			return nil
		})
		if !errors.Is(err, ErrLease) {
			t.Fatal("lost lease not reported", err)
		}
	}
	err = WithSession(ctx, bridge, account, deviceDSN, expected, func(owned context.Context, s *Session) error {
		if retired.Check() == nil || s.Device == retired.Device {
			t.Fatal("reused retired generation")
		}
		retired = s
		return s.Check()
	})
	if err != nil {
		t.Fatal(err)
	}
	if retired.Check() == nil {
		t.Fatal("session remained active after stop")
	}

	testRejectedLink(t, bridgeDSN, deviceDSN, account, expected)
	testGenerations(t, bridge, account, deviceDSN, expected)
	t.Run("inbox-traffic", func(t *testing.T) { testInboxTraffic(t, bridge, account, deviceDSN, expected) })
	testInbox(t, bridge, account, deviceDSN, expected)

	// Simulate a crash after the SDK save but before the bridge commit using
	// an unbound copy of the bridge schema. Leave the original pin intact.
	raw, err := pgx.Connect(ctx, bridgeDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close(ctx)
	if _, err = raw.Exec(ctx, "CREATE SCHEMA unbound"); err != nil {
		t.Fatal(err)
	}
	unbound, err := postgres.Open(ctx, bridgeDSN+"&search_path=unbound")
	if err != nil {
		t.Fatal(err)
	}
	defer unbound.Close()
	if err = unbound.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = unbound.InitializeIdentity(ctx, account, [32]byte{1}); err != nil {
		t.Fatal(err)
	}
	if err = WithSession(ctx, unbound, account, deviceDSN, expected, denied); !errors.Is(err, ErrIdentity) {
		t.Fatal("adopted orphan", err)
	}
	if err = pair(ctx, unbound, account, deviceDSN, phone, never); !errors.Is(err, ErrIdentity) {
		t.Fatal("overwrote orphan", err)
	}
}
