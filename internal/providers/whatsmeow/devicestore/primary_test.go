package devicestore

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	"go.mau.fi/whatsmeow/types/events"
)

func TestPrimaryObservation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		ready := false
		err := observeLogin(func() { ready = true })(t.Context(), func() error {
			if !ready || time.Since(start) != 30*time.Second {
				t.Fatal("early handoff")
			}
			return ErrLease
		})
		if err != ErrLease {
			t.Fatal("ignored lost ownership", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if err := observeLogin(cancel)(ctx, func() error { return nil }); !errors.Is(err, context.Canceled) {
			t.Fatal("accepted cancellation", err)
		}
	})
}

func TestOnlyFreshLogin401AuthorizesRetirement(t *testing.T) {
	rejected := &events.LoggedOut{OnConnect: true, Reason: events.ConnectFailureLoggedOut}
	for _, tc := range []struct {
		name   string
		events []any
		want   bool
	}{
		{"login", []any{rejected}, true},
		{"stream", []any{&events.LoggedOut{Reason: events.ConnectFailureLoggedOut}}, false},
		{"locked", []any{&events.LoggedOut{OnConnect: true, Reason: events.ConnectFailureMainDeviceGone}}, false},
		{"banned", []any{&events.LoggedOut{OnConnect: true, Reason: events.ConnectFailureUnknownLogout}}, false},
		{"connected", []any{&events.Connected{}, rejected}, false},
		{"late connected", []any{rejected, &events.Connected{}}, false},
		{"replaced", []any{&events.StreamReplaced{}, rejected}, false},
		{"disconnect", []any{&events.Disconnected{}, rejected}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &fakeClient{}
			c.start = func(context.Context) error {
				for _, raw := range tc.events {
					c.handler(raw)
				}
				return nil
			}
			err := attempt(t.Context(), &Session{check: func() error { return nil }}, func(context.Context) (client, Online, error) { return c, nil, nil })
			stop, ok := errors.AsType[*sessionStop](err)
			if (ok && stop.login401) != tc.want || !c.closed {
				t.Fatal("unexpected retirement eligibility", err)
			}
		})
	}
}

// Use the fixture device with a separate bridge schema. The real binding and
// inbox must remain usable by the rest of the isolated session tests.
func testRejectedLink(t *testing.T, dsn, device, account string, fp [32]byte) {
	ctx := t.Context()
	key := [32]byte{1}
	raw, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close(ctx)
	exec := func(q string) {
		t.Helper()
		if _, err := raw.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE SCHEMA failed_link;SET search_path=failed_link")
	bridge, err := postgres.Open(ctx, dsn+"&search_path=failed_link")
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	if err := bridge.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = bridge.InitializeIdentity(ctx, account, key); err != nil {
		t.Fatal(err)
	}
	lease, err := bridge.AcquireRuntimeLease(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	if lease.CheckUnusedLink(ctx) != nil || lease.BindDevice(ctx, fp) != nil || lease.Close(ctx) != nil {
		t.Fatal("fixture binding")
	}
	err = WithInbox(ctx, bridge, account, device, fp, key, func(ctx context.Context, s *Session, b *Inbox, l *postgres.RuntimeLease) error {
		if !errors.Is(s.Device.Delete(ctx), ErrIdentity) || Fingerprint(s.Device) != fp {
			t.Fatal("SDK deleted checkpoint")
		}
		reject := func(context.Context, *Session, *Inbox, Online) error {
			return &sessionStop{reason: "logged-out", login401: true}
		}
		if err := retireRejected(ctx, s, b, l, fp, func(context.Context, *Session, *Inbox, Online) error { return errOffline }); !errors.Is(err, ErrEvidence) {
			t.Fatal(err)
		}
		if err := l.RetireRejectedLink(ctx, [32]byte{7}); !errors.Is(err, postgres.ErrDeviceBinding) {
			t.Fatal("wrong pin accepted", err)
		}
		if _, err := b.db.Exec(ctx, `INSERT INTO bifrost_inbox(hash,binding) VALUES ($1,$1)`, fp[:]); err != nil {
			t.Fatal(err)
		}
		if err := retireRejected(ctx, s, b, l, fp, reject); !errors.Is(err, ErrEvidence) {
			t.Fatal("accepted inbox evidence", err)
		}
		if _, err := b.db.Exec(ctx, `DELETE FROM bifrost_inbox WHERE hash=$1`, fp[:]); err != nil {
			t.Fatal(err)
		}
		lateMedia := func(context.Context, *Session, *Inbox, Online) error {
			exec(`INSERT INTO native_media SELECT account_id,'fixture','chat','msg',decode(repeat('00',29),'hex') FROM native_device_bindings`)
			return &sessionStop{reason: "logged-out", login401: true}
		}
		if err := retireRejected(ctx, s, b, l, fp, lateMedia); !errors.Is(err, postgres.ErrDeviceBinding) {
			t.Fatal("accepted media", err)
		}
		exec(`DELETE FROM native_media;INSERT INTO native_message_keys SELECT account_id,'chat','stanza','msg','sender',false FROM native_device_bindings`)
		if err := retireRejected(ctx, s, b, l, fp, nil); !errors.Is(err, postgres.ErrDeviceBinding) {
			t.Fatal("accepted native work", err)
		}
		exec(`DELETE FROM native_message_keys`)
		if pin, err := l.DeviceFingerprint(ctx); err != nil || pin != fp {
			t.Fatal("lost active binding")
		}
		if err := retireRejected(ctx, s, b, l, fp, reject); err != nil {
			return err
		}
		if pin, err := l.DeviceFingerprint(ctx); err != nil || pin != [32]byte{} {
			t.Fatal("still bound")
		}
		if err := l.BindDevice(ctx, fp); !errors.Is(err, postgres.ErrDeviceBinding) {
			t.Fatal("reused retired checkpoint", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := raw.QueryRow(ctx, `SELECT count(*) FROM native_failed_links WHERE account_id=$1 AND fingerprint=$2 AND login_code=401`, account, fp[:]).Scan(&n); err != nil || n != 1 {
		t.Fatal("missing retirement evidence", err)
	}
}
