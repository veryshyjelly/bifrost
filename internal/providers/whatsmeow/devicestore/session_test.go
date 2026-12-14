package devicestore

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/store/sqlstore"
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
	if _, err = bridge.InitializeIdentity(ctx, account, [32]byte{1}); err != nil {
		t.Fatal(err)
	}
	denied := func(context.Context, *Session) error { t.Fatal("unexpected session"); return nil }
	if err = WithSession(ctx, bridge, account, deviceDSN, [32]byte{1}, denied); !errors.Is(err, ErrIdentity) {
		t.Fatal("unexpected empty device outcome", err)
	}
	db, err := openLocked(ctx, deviceDSN, false)
	if err != nil {
		t.Fatal(err)
	}
	d := sqlstore.NewWithDB(db, "postgres", nil).NewDevice()
	id := types.NewADJID("12025550123", 0, 1)
	d.ID = &id
	d.Account = &waAdv.ADVSignedDeviceIdentity{Details: []byte("fixture"), AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64)}
	if err = d.Save(ctx); err != nil {
		t.Fatal(err)
	}
	expected := Fingerprint(d)
	if err = db.Close(); err != nil {
		t.Fatal(err)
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
}
