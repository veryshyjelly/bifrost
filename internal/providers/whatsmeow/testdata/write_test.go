// Compiled alongside the unmodified pinned SDK by scripts/whatsmeow-write-check.sh.
package whatsmeow

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/socket"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

const messageID = "fixture-message"

func fixtureClient(t *testing.T) *Client {
	id := types.NewADJID("12025550123", 0, 1)
	c := NewClient(&store.Device{ID: &id}, nil)
	c.EnableAutoReconnect = false
	c.DisableLoginAutoReconnect = true
	t.Cleanup(c.Disconnect)
	return c
}

// The peer only counts binary frames. No login, device keys, keepalives,
// remote service or external address are involved.
func attach(t *testing.T, c *Client) *websocket.Conn {
	t.Helper()
	peers := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		peers <- peer
	}))
	t.Cleanup(server.Close)
	fs := socket.NewFrameSocket(c.Log, server.Client())
	fs.URL = "ws" + strings.TrimPrefix(server.URL, "http")
	fs.HTTPHeaders.Del("Origin")
	fs.Header = nil
	if err := fs.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Deterministic synthetic transport for byte comparison of the first frame
	// on each socket. No real credentials or real handshake in this fixture.
	h := socket.NewNoiseHandshake()
	h.Start(socket.NoiseStartPattern, nil)
	ns, err := h.Finish(fs, nil, c.onDisconnect)
	if err != nil {
		t.Fatal(err)
	}
	c.socketLock.Lock()
	c.socket = ns
	c.isLoggedIn.Store(true)
	c.socketLock.Unlock()
	c.closeSocketWaitChan()
	peer := <-peers
	t.Cleanup(func() { peer.CloseNow() })
	return peer
}

// Newsletter encoding avoids group, device and key lookups. The response
// wait, disconnect handling and retry are common to all SendMessage targets.
func send(t *testing.T, c *Client, timeout time.Duration) <-chan error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	result := make(chan error, 1)
	go func() {
		to := types.NewJID("123", types.NewsletterServer)
		body := &waE2E.Message{Conversation: new("fixture")}
		_, err := c.SendMessage(ctx, to, body, SendRequestExtra{ID: messageID, Timeout: timeout})
		result <- err
	}()
	return result
}

func ack(t *testing.T, c *Client, code string) bool {
	attrs := waBinary.Attrs{"id": messageID, "t": "1700000000"}
	if code != "" {
		attrs["error"] = code
	}
	return c.receiveResponse(t.Context(), &waBinary.Node{Tag: "ack", Attrs: attrs})
}

func readFrame(t *testing.T, peer *websocket.Conn) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	kind, data, err := peer.Read(ctx)
	if err != nil || kind != websocket.MessageBinary || len(data) <= socket.FrameLengthSize {
		t.Fatalf("missing message frame: %v", err)
	}
	return data
}

func drop(t *testing.T, c *Client, peer *websocket.Conn) {
	t.Helper()
	disconnected := make(chan struct{}, 1)
	c.AddEventHandler(func(event any) {
		if _, ok := event.(*events.Disconnected); ok {
			disconnected <- struct{}{}
		}
	})
	peer.CloseNow()
	select {
	case <-disconnected:
	case <-time.After(3 * time.Second):
		t.Fatal("disconnect not observed")
	}
}

// A normal close is a barrier: every preceding WebSocket frame must arrive
// before it. Do not infer silence from a sleep or a race with the send result.
type observation struct {
	data []byte
	err  error
}

func observe(t *testing.T, peer *websocket.Conn) <-chan observation {
	t.Helper()
	ctx := t.Context()
	ch := make(chan observation, 1)
	go func() { _, data, err := peer.Read(ctx); ch <- observation{data, err} }()
	return ch
}

func requireQuiet(t *testing.T, c *Client, next <-chan observation) {
	t.Helper()
	c.Disconnect()
	got := <-next
	if websocket.CloseStatus(got.err) != websocket.StatusNormalClosure {
		t.Fatalf("expected a clean close without another frame; bytes=%d error=%v", len(got.data), got.err)
	}
}

func TestWriteControls(t *testing.T) {
	t.Run("prewrite", func(t *testing.T) {
		c := fixtureClient(t)
		if err := <-send(t, c, time.Second); !errors.Is(err, ErrNotConnected) {
			t.Fatal(err)
		}
	})
	t.Run("refusal", func(t *testing.T) {
		c := fixtureClient(t)
		peer := attach(t, c)
		done := send(t, c, time.Second)
		readFrame(t, peer)
		if !ack(t, c, "403") {
			t.Fatal("refusal did not reach sender")
		}
		if err := <-done; !errors.Is(err, ErrServerReturnedError) {
			t.Fatal(err)
		}
		requireQuiet(t, c, observe(t, peer))
	})
	t.Run("late_ack", func(t *testing.T) {
		c := fixtureClient(t)
		peer := attach(t, c)
		done := send(t, c, 200*time.Millisecond)
		readFrame(t, peer)
		if err := <-done; !errors.Is(err, ErrMessageTimedOut) {
			t.Fatal(err)
		}
		if ack(t, c, "") {
			t.Fatal("late ACK still matched a waiter")
		}
		requireQuiet(t, c, observe(t, peer))
	})
	t.Run("stream_error_without_reconnect", func(t *testing.T) {
		c := fixtureClient(t)
		peer := attach(t, c)
		done := send(t, c, time.Second)
		readFrame(t, peer)
		c.handleStreamError(t.Context(), &waBinary.Node{Tag: "stream:error", Attrs: waBinary.Attrs{"code": "503"}})
		var disconnected *DisconnectedError
		if err := <-done; !errors.As(err, &disconnected) {
			t.Fatal(err)
		}
		requireQuiet(t, c, observe(t, peer))
	})
	t.Run("retire_before_fresh_client", func(t *testing.T) {
		old := fixtureClient(t)
		peer := attach(t, old)
		done := send(t, old, time.Second)
		readFrame(t, peer)
		drop(t, old, peer)
		old.Disconnect()
		var disconnected *DisconnectedError
		if err := <-done; !errors.As(err, &disconnected) {
			t.Fatalf("expected uncertain disconnect: %v", err)
		}
		// Do not transplant the old request or assume a delayed ACK proves it.
		fresh := fixtureClient(t)
		next := observe(t, attach(t, fresh))
		if ack(t, fresh, "") {
			t.Fatal("new client inherited the old waiter")
		}
		requireQuiet(t, fresh, next)
	})
}

// Positive control: demonstrate the pinned SDK behavior without the fence.
// Re-evaluate this expectation on dependency upgrades; do not remove the fence
// just because a future revision changes its reconnect behavior.
func TestUnsafeSameClientReplayControl(t *testing.T) {
	c := fixtureClient(t)
	peer := attach(t, c)
	done := send(t, c, 3*time.Second)
	first := readFrame(t, peer)
	drop(t, c, peer)
	replacement := attach(t, c)
	next := observe(t, replacement)
	select {
	case err := <-done:
		var disconnected *DisconnectedError
		if !errors.As(err, &disconnected) {
			t.Fatalf("expected uncertain disconnect: %v", err)
		}
		t.Fatal("SDK no longer replayed: review the positive control")
	case second := <-next:
		if second.err != nil || len(second.data) <= socket.FrameLengthSize {
			t.Fatalf("replacement connection failed: %v", second.err)
		}
		matched := ack(t, c, "")
		err := <-done
		if !bytes.Equal(first, second.data) || !matched || err != nil {
			t.Fatal("unexpected replay control outcome", err)
		}
		t.Log("unfenced control: two identical writes before ACK")
	}
}
