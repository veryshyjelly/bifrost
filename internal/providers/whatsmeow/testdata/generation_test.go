// Candidate sender for the isolated SDK probe only. No provider selector or
// production pairing. Each handle owns exactly one client, never reconnected.
package whatsmeow

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type sendFailure string

const (
	errNotAdmitted sendFailure = "no write admitted on this generation"
	errRefused     sendFailure = "server refused message"
)

func (e sendFailure) Error() string { return string(e) }
func (e sendFailure) DeliveryOutcome() (bool, bool, time.Duration) {
	return e == errNotAdmitted, false, 0
}

// Rotation and final stop serialize. The expected handle prevents a delayed
// disconnect callback from replacing the successor of its own generation.
type sender struct {
	mu      sync.Mutex
	current *generation
	ctx     context.Context
	stop    context.CancelFunc
}

func newSender(ctx context.Context) *sender {
	lifetime, stop := context.WithCancel(ctx)
	return &sender{ctx: lifetime, stop: stop}
}

type generation struct {
	client  *Client
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	retired bool
	active  chan struct{}
}

// open attaches a ready transport to a newly constructed client. It must never
// reconnect or publish the client. No SDK call or request moves to its successor.
func (s *sender) replace(old *generation, device *store.Device, open func(context.Context, *Client) error) (*generation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil || s.current != old || device == nil || device.GetJID().IsEmpty() || open == nil {
		return nil, errNotAdmitted
	}
	if old != nil {
		if old.client.Store.GetJID() != device.GetJID() {
			return nil, errNotAdmitted
		}
		old.retire()
	}
	if s.ctx.Err() != nil {
		return nil, errNotAdmitted
	}
	ctx, cancel := context.WithCancel(s.ctx)
	c := NewClient(device, nil)
	c.BackgroundEventCtx = ctx
	c.EnableAutoReconnect = false
	c.InitialAutoReconnect = false
	c.DisableLoginAutoReconnect = true
	c.PreRetryCallback = func(*events.Receipt, types.MessageID, int, *waE2E.Message) bool { return false }
	g := &generation{client: c, ctx: ctx, cancel: cancel}
	if err := open(ctx, c); err != nil || ctx.Err() != nil || !c.IsConnected() || !c.IsLoggedIn() {
		g.retire()
		return nil, errNotAdmitted
	}
	s.current = g
	return g, nil
}

func (s *sender) close() {
	s.stop() // Also interrupt a pending connection before waiting for rotation.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != nil {
		s.current.retire()
	}
}

func (g *generation) retire() {
	g.mu.Lock()
	g.retired = true
	active := g.active
	g.mu.Unlock()
	// Disconnect wakes the SDK's retry waiter. Never hold the admission lock
	// while waiting on the socket, callbacks or a pending send.
	g.client.Disconnect()
	g.cancel()
	if active != nil {
		<-active
	}
}

// run covers the entire Effects.Do, including durable receipt/uncertainty
// recording. Do not queue a second mutation inside the SDK across a rotation.
func (g *generation) run(ctx context.Context, action func() error) error {
	g.mu.Lock()
	if g.retired || g.active != nil || ctx.Err() != nil || g.ctx.Err() != nil || !g.client.IsConnected() || !g.client.IsLoggedIn() {
		g.mu.Unlock()
		return errNotAdmitted
	}
	g.active = make(chan struct{})
	g.mu.Unlock()
	uncertain := true
	defer func() {
		g.mu.Lock()
		if uncertain {
			g.retired = true
		}
		close(g.active)
		g.active = nil
		g.mu.Unlock()
	}()
	err := action()
	uncertain = err != nil && !errors.Is(err, errRefused) && !errors.Is(err, errNotAdmitted)
	return err
}

// Called only inside run, with the frozen request. Cancellation before the
// SDK call is distinguishable from a failure after a possible write.
func (g *generation) write(ctx context.Context, to types.JID, body *waE2E.Message, id types.MessageID) (SendResponse, error) {
	if ctx.Err() != nil || g.ctx.Err() != nil || id == "" {
		return SendResponse{}, errNotAdmitted
	}
	call, cancel := context.WithCancel(ctx)
	defer cancel()
	detach := context.AfterFunc(g.ctx, cancel)
	defer detach()
	resp, err := g.client.SendMessage(call, to, body, SendRequestExtra{ID: id})
	if errors.Is(err, ErrServerReturnedError) {
		return SendResponse{}, errRefused
	}
	// A returned request ID alone is never a receipt. Once admitted, treat
	// cancellation, timeout, disconnect and malformed acknowledgements alike.
	if err != nil || resp.ID != id || resp.Timestamp.Unix() <= 0 {
		return SendResponse{}, delivery.ErrUncertain
	}
	return resp, nil
}
