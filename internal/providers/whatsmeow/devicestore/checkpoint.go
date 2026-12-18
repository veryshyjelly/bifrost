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
	return checkInbox(ctx, bridge, account, dsn, phone, key, nil)
}

// InspectInbox classifies retained rows while both ownership leases are held.
// The callback receives no provider data, identifiers or underlying errors.
func InspectInbox(ctx context.Context, bridge *postgres.Store, account, dsn, phone string, key [32]byte, report func(int64, string) error) error {
	if report == nil {
		return ErrConfig
	}
	_, err := checkInbox(ctx, bridge, account, dsn, phone, key, report)
	return err
}

func checkInbox(ctx context.Context, bridge *postgres.Store, account, dsn, phone string, key [32]byte, report func(int64, string) error) ([32]byte, error) {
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
		s, b, err := load()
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
		if report != nil {
			if err := b.inspect(owned, s.Check, report); err != nil {
				return err
			}
		}
		return s.Check()
	})
	if err != nil {
		return zero, err
	}
	return fp, nil
}
