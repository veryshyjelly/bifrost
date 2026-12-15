package devicestore

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"time"

	"github.com/veryshyjelly/bifrost/internal/postgres"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/socket"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

var ErrSessionStopped = errors.New("native session stopped; operator review required")
var errOffline = errors.New("native device temporarily offline")

// Online runs after authentication only. It must stop admitting work on
// cancellation and drain its handlers before returning. Returning deliberately
// stops the supervisor. Check is scoped to this connection, not the account.
type Online func(ctx context.Context, check func() error) error

// Run holds both leases across the entire loop. No retries of application
// operations: only the transport is replaced, never reconnected in place.
func Run(ctx context.Context, bridge *postgres.Store, account, dsn string, expected [32]byte, online Online) error {
	if bridge == nil || account == "" || expected == [32]byte{} || online == nil {
		return ErrIdentity
	}
	return withOwnership(ctx, bridge, account, dsn, func(ctx context.Context, l *postgres.RuntimeLease, c *deviceStore, check func() error) error {
		return supervise(ctx, func() (*Session, error) { return loadSession(ctx, l, c, check, expected) }, newClient, online)
	})
}

type client interface {
	ConnectContext(context.Context) error
	Disconnect()
	IsLoggedIn() bool
	IsConnected() bool
	AddEventHandler(whatsmeow.EventHandler) uint32
	RemoveEventHandler(uint32) bool
}

func newClient(ctx context.Context, s *Session) client {
	return sdkClient(ctx, s)
}

func sdkClient(ctx context.Context, s *Session) *whatsmeow.Client {
	c := whatsmeow.NewClient(s.Device, nil)
	c.BackgroundEventCtx = ctx
	c.EnableAutoReconnect = false
	c.InitialAutoReconnect = false
	c.DisableLoginAutoReconnect = true
	c.PrePairCallback = func(types.JID, string, string) bool { return false }
	c.PreRetryCallback = func(*events.Receipt, types.MessageID, int, *waE2E.Message) bool { return false }
	c.AutomaticMessageRerequestFromPhone = false
	c.ManualHistorySyncDownload = true
	c.DisableManualHistorySyncReceipt = true
	return c
}

func supervise(ctx context.Context, load func() (*Session, error), factory func(context.Context, *Session) client, online Online) error {
	return reconnect(ctx, func() error {
		s, err := load()
		if err != nil {
			return err
		}
		return attempt(ctx, s, func(gen context.Context) (client, Online, error) { return factory(gen, s), online, nil })
	})
}

func reconnect(ctx context.Context, run func() error) error {
	delay := time.Second
	for {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		start := time.Now()
		err := run()
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		if err != errOffline {
			return err
		}
		if time.Since(start) >= time.Minute {
			delay = time.Second
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(delay):
		}
		delay = min(delay*2, 30*time.Second)
	}
}

func transient(err error) bool {
	if e, ok := errors.AsType[socket.ErrWithStatusCode](err); ok {
		switch e.StatusCode {
		case 408, 500, 501, 502, 503, 504:
			return true
		}
		return false
	}
	var network *net.OpError
	return errors.As(err, &network) || errors.Is(err, socket.ErrSocketClosed) || errors.Is(err, whatsmeow.ErrHandshakeTimeout) || errors.Is(err, context.DeadlineExceeded)
}

func attempt(parent context.Context, s *Session, prepare func(context.Context) (client, Online, error)) (result error) {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(context.Canceled)
	c, online, err := prepare(ctx)
	if err != nil {
		return err
	}
	ready := make(chan struct{}, 1)
	var terminal atomic.Bool
	handler := c.AddEventHandler(func(raw any) {
		switch raw.(type) {
		case *events.Connected:
			select {
			case ready <- struct{}{}:
			default:
			}
		case *events.Disconnected:
			cancel(errOffline)
		case events.PermanentDisconnect, *events.PairError, *events.PairSuccess, *events.QR, *events.ManualLoginReconnect, *events.StreamError:
			terminal.Store(true)
			cancel(ErrSessionStopped)
		}
	})
	defer func() {
		cancel(context.Canceled)
		c.RemoveEventHandler(handler)
		c.Disconnect()
		if terminal.Load() {
			result = ErrSessionStopped
		}
	}()
	if err := s.Check(); err != nil {
		return err
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	timeout := time.AfterFunc(45*time.Second, func() { cancel(errOffline) })
	defer timeout.Stop()
	err = c.ConnectContext(ctx)
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if err != nil {
		if transient(err) {
			return errOffline
		}
		return ErrSessionStopped
	}
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-ready:
	}
	if !timeout.Stop() {
		<-ctx.Done()
		return context.Cause(ctx)
	}
	check := func() error {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		if err := s.Check(); err != nil {
			return err
		}
		if !c.IsConnected() || !c.IsLoggedIn() {
			return ErrSessionStopped
		}
		return context.Cause(ctx)
	}
	if err := check(); err != nil {
		return err
	}
	err = online(ctx, check)
	if err != nil && !errors.Is(err, context.Canceled) && err != errOffline {
		return err
	}
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return err
}
