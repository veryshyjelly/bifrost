package devicestore

import (
	"context"
	"time"

	"github.com/veryshyjelly/bifrost/internal/postgres"
	"go.mau.fi/whatsmeow/types"
)

// PairAndListen holds both leases from the QR through a fresh login. Only the
// encrypted inbox runs: no handoff, worker, automatic retry or history fetch.
func PairAndListen(ctx context.Context, bridge *postgres.Store, account, dsn string, phone types.JID, key [32]byte, show PresentQR, ready func()) error {
	if bridge == nil || show == nil || ready == nil || key == [32]byte{} || bridge.VerifyIdentity(ctx, account, key) != nil {
		return ErrIdentity
	}
	return pairThen(ctx, bridge, account, dsn, phone, qrLink(show), listenAfterPair(account, phone, key, ready, probe))
}

type loginProbe func(context.Context, *Session, *Inbox, Online) error

func listenAfterPair(account string, phone types.JID, key [32]byte, ready func(), connect loginProbe) afterPair {
	return func(owned context.Context, l *postgres.RuntimeLease, c *deviceStore, check func() error, fp [32]byte) error {
		return ownedInbox(owned, l, c, check, account, fp, key, func(ctx context.Context, _ *postgres.RuntimeLease, load inboxLoader) error {
			s, b, err := load()
			if err != nil {
				return err
			}
			if s.Device.GetJID().ToNonAD() != phone {
				return ErrIdentity
			}
			return connect(ctx, s, b, observeLogin(ready))
		})
	}
}

func observeLogin(ready func()) Online {
	return func(ctx context.Context, check func() error) error {
		ready()
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(30 * time.Second):
			return check()
		}
	}
}

func probe(ctx context.Context, s *Session, b *Inbox, online Online) error {
	return attempt(ctx, s, func(gen context.Context) (client, Online, error) {
		b.owned = gen
		c := sdkClient(gen, s)
		c.SynchronousAck = true
		c.EnableEventBufferEnvelope = true
		return c, online, nil
	})
}

// RetireFailedLink is an explicit one-shot probe, never a reaction to runtime
// failure. The old SDK database remains intact and cannot be reused for pairing.
func RetireFailedLink(ctx context.Context, bridge *postgres.Store, account, dsn, phone string, key [32]byte) error {
	fp, err := CheckInbox(ctx, bridge, account, dsn, phone, key)
	if err != nil {
		return err
	}
	return WithInbox(ctx, bridge, account, dsn, fp, key, func(owned context.Context, s *Session, b *Inbox, l *postgres.RuntimeLease) error {
		return retireRejected(owned, s, b, l, fp, probe)
	})
}

func retireRejected(ctx context.Context, s *Session, b *Inbox, l *postgres.RuntimeLease, fp [32]byte, connect loginProbe) error {
	empty := func() bool {
		var ok bool
		return b.db.QueryRow(ctx, `SELECT NOT EXISTS (SELECT FROM bifrost_inbox) AND NOT EXISTS (SELECT FROM bifrost_pending_sync)`).Scan(&ok) == nil && ok
	}
	if err := l.CheckUnusedLink(ctx); err != nil {
		return err
	}
	if !empty() {
		return ErrEvidence
	}
	err := connect(ctx, s, b, func(context.Context, func() error) error { return ErrIdentity })
	stop, ok := err.(*sessionStop)
	if !ok || !stop.login401 || ctx.Err() != nil || s.Check() != nil || Fingerprint(s.Device) != fp || !empty() {
		return ErrEvidence
	}
	return l.RetireRejectedLink(ctx, fp)
}
