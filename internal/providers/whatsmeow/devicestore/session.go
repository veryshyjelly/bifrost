package devicestore

import (
	"context"
	"crypto/sha256"
	"errors"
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
	container := sqlstore.NewWithDB(db, "postgres", nil)
	devices, err := container.GetAllDevices(startup)
	stopStartup()
	if err != nil || len(devices) != 1 || Fingerprint(devices[0]) != expected {
		return ErrIdentity
	}
	owned, cancel := context.WithCancelCause(ctx)
	defer cancel(context.Canceled)
	s := &Session{Device: devices[0]}
	s.check = func() error {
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
	if err = s.Check(); err != nil {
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
				if s.Check() != nil {
					return
				}
			}
		}
	}()
	defer func() { cancel(context.Canceled); <-done }()
	result = run(owned, s)
	if err := s.Check(); err != nil {
		return errors.Join(result, err)
	}
	return result
}
