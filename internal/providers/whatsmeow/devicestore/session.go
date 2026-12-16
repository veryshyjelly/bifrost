package devicestore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"go.mau.fi/util/dbutil"
	"time"

	"github.com/veryshyjelly/bifrost/internal/postgres"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
)

var (
	ErrIdentity = errors.New("verified native device required")
	ErrLease    = errors.New("native session ownership lost")
)

// Fingerprint matches the secondary lab's existing device checkpoint. The
// caller must supply independent, account-bound evidence, never trust on first use.
func Fingerprint(d *store.Device) [32]byte {
	if d == nil || d.GetJID().IsEmpty() || d.IdentityKey == nil || d.IdentityKey.Pub == nil || d.NoiseKey == nil || d.NoiseKey.Pub == nil {
		return [32]byte{}
	}
	h := sha256.New()
	h.Write([]byte(d.GetJID().String()))
	h.Write(d.IdentityKey.Pub[:])
	h.Write(d.NoiseKey.Pub[:])
	return [32]byte(h.Sum(nil))
}

// Session is valid only within WithSession. The callback must drain all
// handlers before returning. Check again at the boundary of each operation.
type Session struct {
	Device *store.Device
	check  func() error
}

func (s *Session) Check() error { return s.check() }

// WithSession acquires the bridge first and the device second. It neither
// pairs nor migrates. A lost lease is terminal, including during shutdown.
func WithSession(ctx context.Context, bridge *postgres.Store, account, dsn string, expected [32]byte, run func(context.Context, *Session) error) (result error) {
	if bridge == nil || account == "" || run == nil || expected == [32]byte{} {
		return ErrIdentity
	}
	return withOwnership(ctx, bridge, account, dsn, func(owned context.Context, l *postgres.RuntimeLease, container *deviceStore, check func() error) error {
		s, err := loadSession(owned, l, container, check, expected)
		if err != nil {
			return err
		}
		return run(owned, s)
	})
}

func loadSession(ctx context.Context, l *postgres.RuntimeLease, c *deviceStore, check func() error, expected [32]byte) (*Session, error) {
	if err := check(); err != nil {
		return nil, err
	}
	saved, err := l.DeviceFingerprint(ctx)
	if err != nil {
		return nil, err
	}
	if saved != expected || expected == [32]byte{} {
		return nil, ErrIdentity
	}
	devices, err := c.GetAllDevices(ctx)
	if err != nil || len(devices) != 1 || Fingerprint(devices[0]) != expected {
		return nil, ErrIdentity
	}
	if err = check(); err != nil {
		return nil, err
	}
	protectDevice(devices[0])
	return &Session{Device: devices[0], check: check}, nil
}

type deviceStore struct {
	*sqlstore.Container
	raw     *sql.DB
	wrapped *dbutil.Database
}

type operation func(context.Context, *postgres.RuntimeLease, *deviceStore, func() error) error

func withOwnership(ctx context.Context, bridge *postgres.Store, account, dsn string, run operation) (result error) {
	lease, err := bridge.AcquireRuntimeLease(ctx, account)
	if err != nil {
		return err
	}
	defer func() {
		release, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := lease.Close(release); err != nil {
			result = errors.Join(result, ErrLease)
		}
	}()
	startup, stopStartup := context.WithTimeout(ctx, 30*time.Second)
	defer stopStartup()
	db, err := openLocked(startup, dsn, false)
	if err != nil {
		return err
	}
	defer db.Close()
	if err = verify(startup, db); err != nil {
		return err
	}
	wrapped, err := dbutil.NewWithDB(db, "postgres")
	if err != nil {
		return ErrAccess
	}
	container := &deviceStore{sqlstore.NewWithWrappedDB(wrapped, nil), db, wrapped}
	stopStartup()
	owned, cancel := context.WithCancelCause(ctx)
	defer cancel(context.Canceled)
	check := func() error {
		if err := context.Cause(owned); err != nil {
			return err
		}
		ping, stop := context.WithTimeout(owned, 3*time.Second)
		defer stop()
		if lease.Check(ping) != nil || db.PingContext(ping) != nil {
			cancel(ErrLease)
		}
		return context.Cause(owned)
	}
	if err = check(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-owned.Done():
				return
			case <-ticker.C:
				if check() != nil {
					return
				}
			}
		}
	}()
	defer func() { cancel(context.Canceled); <-done }()
	result = run(owned, lease, container, check)
	if err := check(); err != nil {
		return errors.Join(result, err)
	}
	return result
}

// The SDK calls Delete on several logout-like events, including temporary
// account locks. A transport event must never destroy recovery evidence.
type retainedContainer struct{ store.DeviceContainer }

func protectDevice(d *store.Device) { d.Container = retainedContainer{d.Container} }
func (r retainedContainer) PutDevice(ctx context.Context, d *store.Device) error {
	// First save initializes the SDK stores and replaces Container.
	if !d.Initialized {
		defer func() { d.Container = r }()
	}
	return r.DeviceContainer.PutDevice(ctx, d)
}
func (retainedContainer) DeleteDevice(context.Context, *store.Device) error { return ErrIdentity }
