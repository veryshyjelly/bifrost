package devicestore

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	native "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

var ErrInboxBlocked = errors.New("native inbox handoff blocked; retained for review")

// InboxHealth separates an ordered wait from isolated parser rejections.
type InboxHealth struct {
	blocked  atomic.Bool
	isolated atomic.Int64
}

func (s *InboxHealth) Isolated() int64 { return s.isolated.Load() }

func (s *InboxHealth) Blocked() bool { return s != nil && s.blocked.Load() }

type RuntimeConfig struct {
	AllowPrivateRetry           func() bool
	Health                      *InboxHealth
	Account, Session, DeviceDSN string
	Fingerprint, Key            [32]byte
	MaxBytes                    int64
}

func (RuntimeConfig) String() string   { return "native runtime (private)" }
func (RuntimeConfig) GoString() string { return "devicestore.RuntimeConfig{private}" }

// RunInbox keeps both leases through backoff and shutdown. Run must drain its
// consumers on cancellation. Neither the client nor the lease escapes to them.
func RunInbox(ctx context.Context, bridge *postgres.Store, c RuntimeConfig, run func(context.Context, *native.Generation) error) error {
	if run == nil || c.Session == "" || c.MaxBytes < 1024 || c.MaxBytes > 1<<53-1 {
		return ErrConfig
	}
	return runGeneration(ctx, bridge, c, func(active context.Context, b *Inbox, check func() error, g *native.Generation, r native.Receiver) error {
		b.health = c.Health
		return b.serve(active, check, r.Admit, func(work context.Context) error { return run(work, g) })
	})
}

// CaptureSecondary is a bounded diagnostic for an explicitly authorized test
// device. It makes no handoff attempts, even if the queue is empty on login.
// Only the authentication signal escapes; no sender or delivery capability.
func CaptureSecondary(ctx context.Context, bridge *postgres.Store, c RuntimeConfig, ready func()) error {
	if ready == nil || c.Session != "secondary-lab" || c.MaxBytes < 1024 || c.MaxBytes > 1<<53-1 {
		return ErrConfig
	}
	c.AllowPrivateRetry = nil // Diagnostics never authorize outgoing traffic.
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	return runGeneration(ctx, bridge, c, func(active context.Context, _ *Inbox, _ func() error, g *native.Generation, _ native.Receiver) error {
		if _, err := g.Session(active, c.Session); err != nil {
			return err
		}
		ready()
		<-active.Done()
		return context.Cause(active)
	})
}

type generationHandler func(context.Context, *Inbox, func() error, *native.Generation, native.Receiver) error

func runGeneration(ctx context.Context, bridge *postgres.Store, c RuntimeConfig, handle generationHandler) error {
	return ownInbox(ctx, bridge, c.Account, c.DeviceDSN, c.Fingerprint, c.Key, func(owned context.Context, l *postgres.RuntimeLease, load inboxLoader) error {
		return reconnect(owned, func() error {
			s, b, err := load()
			if err != nil {
				return err
			}
			self, found, err := bridge.SelfIdentity(owned, c.Account)
			phone, valid := identity.PhoneID(s.Device.GetJID().User)
			if err != nil || !valid || found && phone != self {
				return ErrIdentity
			}
			return attempt(owned, s, func(gen context.Context) (client, Online, error) {
				b.owned = gen
				if err := b.prepareProtocol(gen, s.Device); err != nil {
					return nil, nil, err
				}
				clientSDK := sdkClient(gen, s)
				clientSDK.SynchronousAck = true
				clientSDK.EnableEventBufferEnvelope = true
				g, r, err := native.PrepareGeneration(gen, clientSDK, l, s.Check, c.Session, c.Fingerprint, c.MaxBytes, c.AllowPrivateRetry)
				if err != nil {
					return nil, nil, err
				}
				return clientSDK, func(active context.Context, check func() error) error {
					return handle(active, b, check, g, r)
				}, nil
			})
		})
	})
}

// One reader only. Replay committed rows before starting any workers, then
// coalesce transaction notifications. Periodic scans cover missed wakeups.
func (b *Inbox) serve(ctx context.Context, check func() error, admit func(context.Context, *events.Message) error, run func(context.Context) error) error {
	// Only sequence numbers live in memory. A fresh generation rechecks
	// every sealed row; no acknowledgement, payload copy or high-water mark.
	reader := &inboxReader{}
	// Normal worker completion must not cancel a pgx query on the single
	// advisory-lock connection. Stop between rows; parent cancellation
	// and lease loss still interrupt operations immediately.
	stop := make(chan struct{})
	if b.health != nil {
		b.health.isolated.Store(0)
		b.health.blocked.Store(false)
	}
	drain := func(active context.Context) error {
		for {
			select {
			case <-stop:
				return nil
			default:
			}
			if err := context.Cause(active); err != nil {
				return err
			}
			if err := check(); err != nil {
				return err
			}
			more, err := b.handoff(active, admit, reader)
			if cause := context.Cause(active); cause != nil {
				return cause
			}
			if err != nil {
				return ErrInboxBlocked
			}
			if b.health != nil {
				b.health.isolated.Store(int64(len(reader.isolated)))
				b.health.blocked.Store(reader.waiting)
			}
			if !more {
				return check()
			}
		}
	}
	if err := drain(ctx); err != nil {
		return err
	}
	work, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-work.Done():
				return
			case <-b.wake:
			case <-ticker.C:
			}
			if err := drain(work); err != nil {
				cancel(err)
				return
			}
		}
	}()
	defer cancel(context.Canceled)
	err := func() error {
		defer func() { close(stop); <-done }()
		return run(work)
	}()
	if cause := context.Cause(work); cause != nil && (err == nil || errors.Is(err, context.Canceled)) {
		return cause
	}
	return err
}
