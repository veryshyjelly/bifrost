package whatsmeow

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/identity"
	wm "go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

type retryFixture struct {
	GenerationStore
	store.ContactStore
	store.LIDStore
	pn, lid types.JID
	client  *wm.Client
	sender  *Sender
	wire    mediaClient
	ack     identity.NativeSendReceipt
	paused  bool
	verify  func() (bool, error)
}

func (f *retryFixture) CanRetryNative(ctx context.Context, fp [32]byte, ack identity.NativeSendReceipt) (bool, error) {
	if ctx.Err() != nil || ack != f.ack || fp != [32]byte{1} {
		return false, identity.ErrConflict
	}
	return f.verify()
}
func (f *retryFixture) GetLIDForPN(_ context.Context, pn types.JID) (types.JID, error) {
	if pn != f.pn {
		return types.EmptyJID, nil
	}
	return f.lid, nil
}
func (f *retryFixture) GetPNForLID(_ context.Context, lid types.JID) (types.JID, error) {
	if lid != f.lid {
		return types.EmptyJID, nil
	}
	return f.pn, nil
}

func newRetryFixture(t *testing.T, media bool) *retryFixture {
	t.Helper()
	self := types.NewADJID("12025550999", 0, 1)
	f := &retryFixture{pn: types.NewJID("12025550123", types.DefaultUserServer), lid: types.NewJID("998811223344", types.HiddenUserServer), verify: func() (bool, error) { return true, nil }}
	f.client = wm.NewClient(&store.Device{ID: &self, LID: types.NewJID("998811223399", types.HiddenUserServer), Contacts: f, LIDs: f}, nil)
	g, _, err := PrepareGeneration(t.Context(), f.client, f, func() error { return nil }, "session", [32]byte{1}, 1024, func() bool { return !f.paused })
	if err != nil || f.client.PreRetryCallback == nil {
		t.Fatalf("missing callback: %v", err)
	}
	// Keep the real callback and cache, replace only the offline transport.
	f.sender = g.Sender
	f.sender.client = &f.wire
	f.sender.check = func() error { return nil }
	f.wire.wireChat = f.lid
	var resp *sdk.MessageResponse
	if media {
		resp, err = f.sender.SendMedia(t.Context(), "session", "photo", sdk.SendMediaRequest{ChatID: packetChat, Base64: "YWJj", Mimetype: "image/jpeg", Caption: "fixture"}, "key")
	} else {
		resp, err = f.sender.SendText(t.Context(), "session", sdk.SendTextRequest{ChatID: packetChat, Text: "fixture"}, "key")
	}
	if err != nil {
		t.Fatal(err)
	}
	f.ack = identity.NativeSendReceipt{Session: "session", Self: "12025550999@c.us", Chat: packetChat, Stanza: stanza("session", "key"), Timestamp: resp.Timestamp}
	return f
}
func (f *retryFixture) receipt(device uint16) *events.Receipt {
	sender := f.lid
	sender.Device = device
	return &events.Receipt{Type: types.ReceiptTypeRetry, MessageIDs: []string{f.ack.Stanza}, MessageSource: types.MessageSource{Chat: f.lid, Sender: sender}}
}
func (f *retryFixture) allow(r *events.Receipt, count int) bool {
	return f.client.PreRetryCallback(r, f.ack.Stanza, count, f.wire.packet)
}

func TestPrivateRetrySDK(t *testing.T) {
	for _, media := range []bool{false, true} {
		f := newRetryFixture(t, media)
		// Exercise the pinned SDK's real receipt parser, cache and callback
		// order, stopping at the decision before any device or network I/O.
		client := f.client.DangerousInternals()
		id := f.ack.Stanza
		if err := client.AddRecentMessage(t.Context(), f.lid, id, f.wire.packet, nil); err != nil {
			t.Fatal(err)
		}
		now := strconv.FormatInt(f.ack.Timestamp, 10)
		node := &waBinary.Node{Tag: "receipt", Attrs: waBinary.Attrs{"type": "retry", "id": id, "from": f.receipt(2).Sender, "sender_pn": f.pn, "t": now}, Content: []waBinary.Node{{Tag: "retry", Attrs: waBinary.Attrs{"count": "1", "id": id, "t": now}}}}
		receipt, _, err := client.ParseReceipt(node)
		if err != nil {
			t.Fatal(err)
		}
		gate := f.client.PreRetryCallback
		var decisions []bool
		f.client.PreRetryCallback = func(r *events.Receipt, id string, n int, m *waE2E.Message) bool {
			decisions = append(decisions, gate(r, id, n, m))
			return false
		}
		for range 2 {
			if err = client.HandleRetryReceipt(t.Context(), receipt, node); err != nil {
				t.Fatal(err)
			}
		}
		uploads := 0
		if media {
			uploads++
		}
		if len(decisions) != 2 || !decisions[0] || decisions[1] || f.wire.attempts != 1 || f.wire.uploads != uploads {
			t.Fatalf("media=%t decisions=%v attempts=%d uploads=%d", media, decisions, f.wire.attempts, f.wire.uploads)
		}
	}
}

func TestPrivateRetryDiagnostic(t *testing.T) {
	f := newRetryFixture(t, false)
	var out bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	if !f.allow(f.receipt(0), 1) || f.allow(f.receipt(0), 1) {
		t.Fatal("unexpected retry decision")
	}
	var entry map[string]any
	if err := json.Unmarshal(out.Bytes(), &entry); err != nil || len(entry) != 4 || entry["time"] == nil || entry["level"] != "INFO" || entry["msg"] != "native private retry authorized" || entry["count"] != float64(1) {
		t.Fatal("expected only standard log fields and retry count")
	}
	passive := wm.NewClient(f.client.Store, nil)
	if _, _, err := PrepareGeneration(t.Context(), passive, f, func() error { return nil }, "session", [32]byte{1}, 1024, nil); err != nil {
		t.Fatal(err)
	}
	if passive.UseRetryMessageStore || passive.PreRetryCallback == nil || passive.PreRetryCallback(f.receipt(0), f.ack.Stanza, 2, f.wire.packet) {
		t.Fatal("passive generation must refuse SDK retries")
	}
}

func TestPrivateRetryScope(t *testing.T) {
	f := newRetryFixture(t, false)
	other := types.NewJID("12025550998", types.DefaultUserServer)
	for name, change := range map[string]func(*events.Receipt){
		"read":               func(r *events.Receipt) { r.Type = types.ReceiptTypeRead },
		"group":              func(r *events.Receipt) { r.IsGroup = true },
		"self":               func(r *events.Receipt) { r.IsFromMe = true },
		"other sender":       func(r *events.Receipt) { r.Sender = other },
		"other chat":         func(r *events.Receipt) { r.Chat = other; r.Sender = other },
		"broadcast":          func(r *events.Receipt) { r.Chat = types.StatusBroadcastJID; r.Sender = r.Chat },
		"other recipient":    func(r *events.Receipt) { r.MessageSender = other },
		"conflicting alias":  func(r *events.Receipt) { r.SenderAlt = other; r.SenderAlt.Device = 1 },
		"conflicting device": func(r *events.Receipt) { r.SenderAlt = f.pn; r.SenderAlt.Device = 2 },
		"same digits":        func(r *events.Receipt) { r.Chat = types.NewJID(f.pn.User, types.HiddenUserServer); r.Sender = r.Chat },
		"other id":           func(r *events.Receipt) { r.MessageIDs = []string{stanza("session", "other")} },
		"multiple":           func(r *events.Receipt) { r.MessageIDs = append(r.MessageIDs, "other") },
	} {
		r := f.receipt(1)
		change(r)
		if f.allow(r, 1) {
			t.Fatal(name)
		}
	}
	r := f.receipt(1)
	altered := proto.CloneOf(f.wire.packet)
	altered.ExtendedTextMessage.Text = proto.String("changed")
	if f.client.PreRetryCallback(r, f.ack.Stanza, 1, altered) || f.allow(r, 0) || f.allow(r, 5) || f.allow(nil, 1) {
		t.Fatal("accepted changed packet or invalid count")
	}
	original := f.lid
	f.lid = types.NewJID("998811223355", types.HiddenUserServer)
	if f.allow(r, 1) || f.allow(f.receipt(1), 1) {
		t.Fatal("accepted remapped destination")
	}
	f.lid = original
	r.Chat, r.Sender = f.pn, f.pn
	r.Sender.Device = 1
	if !f.allow(r, 1) || f.allow(f.receipt(1), 1) || !f.allow(f.receipt(1), 3) || f.allow(r, 2) {
		t.Fatal("phone and LID must share the device budget")
	}
	for device := uint16(2); device <= 6; device++ {
		if f.allow(f.receipt(device), 1) != (device <= 5) {
			t.Fatal("unexpected device budget", device)
		}
	}
}

func TestPrivateRetryCommitAndFences(t *testing.T) {
	f := newRetryFixture(t, false)
	r := f.receipt(0)
	checks := 0
	f.verify = func() (bool, error) { checks++; return checks == 2, nil }
	if !f.allow(r, 1) || checks != 2 {
		t.Fatal("early receipt did not wait for confirmation")
	}
	f.verify = func() (bool, error) { return false, nil }
	if f.allow(r, 2) {
		t.Fatal("missing commit")
	}
	f.verify = func() (bool, error) { return true, context.Canceled }
	if f.allow(r, 2) {
		t.Fatal("database error")
	}
	f.verify = func() (bool, error) { f.paused = true; return true, nil }
	if f.allow(r, 2) || f.allow(r, 2) {
		t.Fatal("release pause")
	}
	f.paused = false
	f.verify = func() (bool, error) { return true, nil }
	f.sender.check = func() error { return context.Canceled }
	if f.allow(r, 2) {
		t.Fatal("lost lease")
	}
	f.sender.check = func() error { return nil }
	if !f.allow(r, 2) {
		t.Fatal("denials should not consume budget")
	}
	f.sender.retries.find(f.ack.Stanza).until = time.Now().Add(-time.Second)
	if f.allow(r, 3) {
		t.Fatal("expired packet")
	}
}

func TestPrivateRetryRace(t *testing.T) {
	f := newRetryFixture(t, false)
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if f.allow(f.receipt(0), 1) {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	if allowed.Load() != 1 {
		t.Fatal("duplicate callbacks", allowed.Load())
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.sender.generation = ctx
	f.verify = func() (bool, error) { cancel(); return true, nil }
	if f.allow(f.receipt(0), 2) {
		t.Fatal("stale generation")
	}
}

func TestPrivateRetryMutations(t *testing.T) {
	for _, edit := range []bool{false, true} {
		f := newRetryFixture(t, false)
		c := &actionClient{interactionClient: f.client, target: identity.NativeInteraction{Stanza: f.ack.Stanza, Sender: f.ack.Self, Own: true}}
		f.sender.client, f.sender.targets = c, c
		var err error
		if edit {
			_, err = f.sender.Edit(t.Context(), "session", sdk.EditMessageRequest{ChatID: packetChat, MessageID: "retained", Body: "changed"})
		} else {
			err = f.sender.DeleteMessage(t.Context(), "session", sdk.DeleteMessageRequest{ChatID: packetChat, MessageID: "retained", ForEveryone: proto.Bool(true)})
		}
		if err != nil || f.allow(f.receipt(0), 1) || f.sender.retries.next != 1 {
			t.Fatal("mutation allowed retry or registered a new send", err)
		}
	}
}

func TestPrivateRetryBeforeAck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newRetryFixture(t, false)
		s := f.sender
		// The SDK already has the packet. Model SendMessage still owning
		// the transport before its validated response has registered it.
		s.mu.Lock()
		s.retired = true
		s.retries.recent[0] = nil
		decision := make(chan bool, 1)
		go func() { decision <- f.allow(f.receipt(0), 1) }()
		synctest.Wait()
		if len(decision) != 0 {
			t.Fatal("decided before ACK")
		}
		s.rememberPacket(f.pn, wm.SendResponse{ID: f.ack.Stanza, Timestamp: time.Unix(f.ack.Timestamp, 0), Chat: f.lid}, f.wire.packet)
		s.retired = false
		s.mu.Unlock()
		if !<-decision {
			t.Fatal("did not see acknowledgement")
		}
	})
}

func TestPrivateRetryLostAck(t *testing.T) {
	f := newRetryFixture(t, false)
	original := f.wire.packet
	f.wire.result = "lost"
	_, err := f.sender.SendText(t.Context(), "session", sdk.SendTextRequest{ChatID: packetChat, Text: "uncertain"}, "next")
	missing := stanza("session", "next")
	if err == nil || !f.sender.retired || f.sender.retries.find(missing) != nil {
		t.Fatal("registered unconfirmed packet")
	}
	r := f.receipt(0)
	if f.client.PreRetryCallback(r, f.ack.Stanza, 1, original) {
		t.Fatal("retired client answered an old receipt")
	}
	r.MessageIDs = []string{missing}
	if f.client.PreRetryCallback(r, missing, 1, f.wire.packet) {
		t.Fatal("answered after lost ACK")
	}
}

func TestPrivateRetryBoundedCache(t *testing.T) {
	f := newRetryFixture(t, false)
	s := f.sender
	for i := range len(s.retries.recent) {
		s.rememberPacket(f.pn, wm.SendResponse{ID: stanza("session", strconv.Itoa(i)), Timestamp: time.Now(), Chat: f.lid}, f.wire.packet)
	}
	if s.retries.find(f.ack.Stanza) != nil || f.allow(f.receipt(0), 1) {
		t.Fatal("evicted message still eligible")
	}
}
