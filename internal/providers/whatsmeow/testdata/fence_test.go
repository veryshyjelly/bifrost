package whatsmeow

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func start(t *testing.T) (*sender, *generation, *websocket.Conn) {
	t.Helper()
	s := newSender(t.Context())
	t.Cleanup(s.close)
	g, p := rotate(t, s, nil)
	return s, g, p
}

func rotate(t *testing.T, s *sender, old *generation) (*generation, *websocket.Conn) {
	t.Helper()
	id := types.NewADJID("12025550123", 0, 1)
	var peer *websocket.Conn
	g, err := s.replace(old, &store.Device{ID: &id}, func(ctx context.Context, c *Client) error {
		if c.EnableAutoReconnect || c.InitialAutoReconnect || !c.DisableLoginAutoReconnect || c.PreRetryCallback == nil || c.PreRetryCallback(nil, messageID, 1, nil) {
			t.Fatal("SDK retries enabled")
		}
		if old != nil {
			old.mu.Lock()
			defer old.mu.Unlock()
			if !old.retired || old.active != nil || old.client == c || old.client.IsConnected() {
				t.Fatal("overlapping generation")
			}
		}
		peer = attach(t, c)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return g, peer
}

func writeFixture(ctx context.Context, g *generation, id string) error {
	return g.run(ctx, func() error {
		_, err := g.write(ctx, types.NewJID("123", types.NewsletterServer), &waE2E.Message{Conversation: new("fixture")}, id)
		return err
	})
}
func begin(ctx context.Context, g *generation, id string) <-chan error {
	done := make(chan error, 1)
	go func() { done <- writeFixture(ctx, g, id) }()
	return done
}

func TestFencedStreamFault(t *testing.T) {
	s, old, p := start(t)
	if err := writeFixture(t.Context(), old, ""); !errors.Is(err, errNotAdmitted) {
		t.Fatal("missing frozen ID admitted")
	}
	done := begin(t.Context(), old, messageID)
	readFrame(t, p)
	old.client.handleStreamError(t.Context(), &waBinary.Node{Tag: "stream:error", Attrs: waBinary.Attrs{"code": "503"}})
	quiet := observe(t, p)
	fresh, replacement := rotate(t, s, old)
	if err := <-done; !errors.Is(err, delivery.ErrUncertain) {
		t.Fatal(err)
	}
	if websocket.CloseStatus((<-quiet).err) != websocket.StatusNormalClosure {
		t.Fatal("unexpected old-socket write")
	}
	requireQuiet(t, fresh.client, observe(t, replacement))
}

func TestFencedReconnect(t *testing.T) {
	ctx := t.Context()
	s, old, p := start(t)
	done := begin(ctx, old, messageID)
	readFrame(t, p)
	if err := writeFixture(ctx, old, "competing"); !errors.Is(err, errNotAdmitted) {
		t.Fatal("queued concurrent mutation", err)
	}
	drop(t, old.client, p)
	fresh, replacement := rotate(t, s, old)
	if err := <-done; !errors.Is(err, delivery.ErrUncertain) {
		t.Fatal(err)
	}
	if err := writeFixture(ctx, old, "stale"); !errors.Is(err, errNotAdmitted) {
		t.Fatal("stale send", err)
	}
	if _, err := s.replace(old, old.client.Store, func(context.Context, *Client) error {
		t.Fatal("stale callback ran")
		return nil
	}); !errors.Is(err, errNotAdmitted) {
		t.Fatal("stale reconnect", err)
	}
	if ack(t, old.client, "") || ack(t, fresh.client, "") {
		t.Fatal("stale ACK accepted")
	}
	requireQuiet(t, fresh.client, observe(t, replacement))
}

func TestFencedNewWork(t *testing.T) {
	s, old, p := start(t)
	done := begin(t.Context(), old, messageID)
	readFrame(t, p)
	drop(t, old.client, p)
	fresh, replacement := rotate(t, s, old)
	if err := <-done; !errors.Is(err, delivery.ErrUncertain) {
		t.Fatal(err)
	}
	// A separate stream can make progress without inheriting an earlier waiter.
	second := begin(t.Context(), fresh, "new-id")
	readFrame(t, replacement)
	if ack(t, fresh.client, "") || !fresh.client.receiveResponse(t.Context(), &waBinary.Node{Tag: "ack", Attrs: waBinary.Attrs{"id": "new-id", "t": "1700000001"}}) {
		t.Fatal("receipt scope")
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	requireQuiet(t, fresh.client, observe(t, replacement))
}

func TestFencedOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"refused", errRefused},
		{"cancelled", delivery.ErrUncertain},
		{"missing_timestamp", delivery.ErrUncertain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, g, p := start(t)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			done := begin(ctx, g, messageID)
			readFrame(t, p)
			switch tc.name {
			case "refused":
				ack(t, g.client, "403")
			case "cancelled":
				cancel()
			case "missing_timestamp":
				g.client.receiveResponse(ctx, &waBinary.Node{Tag: "ack", Attrs: waBinary.Attrs{"id": messageID}})
			}
			if err := <-done; !errors.Is(err, tc.want) {
				t.Fatal(err)
			}
			if tc.want == delivery.ErrUncertain {
				if ack(t, g.client, "") {
					t.Fatal("accepted late receipt")
				}
				if err := writeFixture(t.Context(), g, messageID); !errors.Is(err, errNotAdmitted) {
					t.Fatal("admitted post-uncertainty write")
				}
			}
			requireQuiet(t, g.client, observe(t, p))
		})
	}
}

func TestStopDuringReplacement(t *testing.T) {
	s, old, peer := start(t)
	done := begin(t.Context(), old, messageID)
	readFrame(t, peer)
	drop(t, old.client, peer)
	opening := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := s.replace(old, old.client.Store, func(ctx context.Context, _ *Client) error {
			close(opening)
			<-ctx.Done()
			return ctx.Err()
		})
		result <- err
	}()
	<-opening
	s.close()
	if !errors.Is(<-done, delivery.ErrUncertain) || !errors.Is(<-result, errNotAdmitted) {
		t.Fatal("replacement survived shutdown")
	}
	if _, err := s.replace(old, old.client.Store, func(context.Context, *Client) error {
		t.Fatal("stale callback ran")
		return nil
	}); !errors.Is(err, errNotAdmitted) {
		t.Fatal("reopened stopped sender")
	}
}

func TestFencedRotationWaitsForOutcome(t *testing.T) {
	s, old, peer := start(t)
	ctx := t.Context()
	// Freeze the action after its interrupted send, as if recording the
	// outcome were slow. The replacement must not open at the SDK boundary.
	recording := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- old.run(ctx, func() error {
			_, err := old.write(ctx, types.NewJID("123", types.NewsletterServer), &waE2E.Message{Conversation: new("fixture")}, messageID)
			close(recording)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return err
		})
	}()
	readFrame(t, peer)
	drop(t, old.client, peer)
	type result struct {
		g   *generation
		err error
	}
	results := make(chan result, 2)
	opened := make(chan *websocket.Conn, 2)
	for range 2 {
		go func() {
			g, err := s.replace(old, old.client.Store, func(_ context.Context, c *Client) error {
				opened <- attach(t, c)
				return nil
			})
			results <- result{g, err}
		}()
	}
	<-recording
	<-old.ctx.Done()
	select {
	case <-opened:
		t.Fatal("opened before outcome recorded")
	default:
	}
	close(release)
	if !errors.Is(<-done, delivery.ErrUncertain) {
		t.Fatal("ambiguous send not preserved")
	}
	first, second := <-results, <-results
	if first.err != nil {
		first, second = second, first
	}
	if first.err != nil || !errors.Is(second.err, errNotAdmitted) || len(opened) != 1 {
		t.Fatal("two rotations of one generation")
	}
	requireQuiet(t, first.g.client, observe(t, <-opened))
}
