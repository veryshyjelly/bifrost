package devicestore

import (
	"context"
	"time"

	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	"go.mau.fi/whatsmeow/types"
)

// CheckInbox verifies the checkpoint saved by Pair against the independently
// supplied phone and the actual SDK device. It neither dials nor admits rows.
// RunInbox rechecks the immutable pin under both leases on every generation.
func CheckInbox(ctx context.Context, bridge *postgres.Store, account, dsn, phone string, key [32]byte) ([32]byte, error) {
	var zero [32]byte
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if bridge == nil || account == "" || dsn == "" || !phoneUser.MatchString(phone) || key == zero || bridge.VerifyIdentity(ctx, account, key) != nil {
		return zero, ErrIdentity
	}
	lease, err := bridge.AcquireRuntimeLease(ctx, account)
	if err != nil {
		return zero, err
	}
	fp, err := lease.DeviceFingerprint(ctx)
	release, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if lease.Close(release) != nil {
		return zero, ErrLease
	}
	if err != nil || fp == zero {
		return zero, ErrIdentity
	}
	err = ownInbox(ctx, bridge, account, dsn, fp, key, func(owned context.Context, _ *postgres.RuntimeLease, load inboxLoader) error {
		s, _, err := load()
		if err != nil {
			return err
		}
		if s.Device.GetJID().ToNonAD() != types.NewJID(phone, types.DefaultUserServer) {
			return ErrIdentity
		}
		retained, found, err := bridge.SelfIdentity(owned, account)
		expected, ok := identity.PhoneID(phone)
		if err != nil || !ok || found && retained != expected {
			return ErrIdentity
		}
		return s.Check()
	})
	if err != nil {
		return zero, err
	}
	return fp, nil
}
