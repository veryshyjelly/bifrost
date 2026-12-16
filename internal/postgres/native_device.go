package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/veryshyjelly/bifrost/internal/postgres/db"
)

var ErrDeviceBinding = errors.New("native device checkpoint unavailable or already bound")

// DeviceFingerprint uses the owning session, never an independently pooled
// connection. A zero value without an error means an unbound account.
func (l *RuntimeLease) DeviceFingerprint(ctx context.Context) ([32]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return [32]byte{}, ErrRuntimeLeaseLost
	}
	raw, err := db.New(l.conn).NativeDeviceFingerprint(ctx, l.account)
	if errors.Is(err, pgx.ErrNoRows) {
		return [32]byte{}, nil
	}
	if err != nil || len(raw) != 32 || [32]byte(raw) == [32]byte{} {
		return [32]byte{}, ErrDeviceBinding
	}
	return [32]byte(raw), nil
}

// BindDevice never replaces a prior checkpoint, even for the same keys.
func (l *RuntimeLease) BindDevice(ctx context.Context, fp [32]byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return ErrRuntimeLeaseLost
	}
	if fp == [32]byte{} {
		return ErrDeviceBinding
	}
	n, err := db.New(l.conn).BindNativeDevice(ctx, db.BindNativeDeviceParams{AccountID: l.account, Fingerprint: fp[:]})
	if err != nil || n != 1 {
		return ErrDeviceBinding
	}
	return nil
}

// RetireRejectedLink is only for the explicit login-401 recovery probe. The
// compare-and-move and evidence insert share one statement on the owning session.
func (l *RuntimeLease) RetireRejectedLink(ctx context.Context, fp [32]byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return ErrRuntimeLeaseLost
	}
	if fp == [32]byte{} || l.media == nil {
		return ErrDeviceBinding
	}
	n, err := db.New(l.conn).RetireRejectedLink(ctx, db.RetireRejectedLinkParams{AccountID: l.account, Fingerprint: fp[:]})
	if err != nil || n != 1 {
		return ErrDeviceBinding
	}
	l.media = nil
	return nil
}

// CheckUnusedLink guards first pairing and retirement before any live probe.
func (l *RuntimeLease) CheckUnusedLink(ctx context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return ErrRuntimeLeaseLost
	}
	ready, err := db.New(l.conn).NativeLinkUnused(ctx, l.account)
	if err != nil || !ready {
		return ErrDeviceBinding
	}
	return nil
}
