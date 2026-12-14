// Isolated callback/transport probe. Never register these synthetic events on a live client.
package whatsmeow

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"go.mau.fi/libsignal/protocol"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/socket"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func fixtureDeviceID() types.JID { return types.NewADJID("12025550123", 0, 1) }

func inboundClient(t *testing.T, dsn string, init bool) *Client {
	t.Helper()
	return inboundDevice(t, dsn, fixtureDeviceID(), init)
}

func inboundDevice(t *testing.T, dsn string, id types.JID, init bool) *Client {
	t.Helper()
	ctx := t.Context()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("device database configuration")
	}
	s := sqlstore.NewWithDB(stdlib.OpenDB(*cfg), "postgres", nil)
	t.Cleanup(func() { s.Close() })
	if init {
		if err := s.Upgrade(ctx); err != nil {
			t.Fatal(err)
		}
		dev := s.NewDevice()
		dev.ID = &id
		dev.LID = types.NewJID("567", types.HiddenUserServer)
		dev.Account = &waAdv.ADVSignedDeviceIdentity{
			Details: []byte("fixture"), AccountSignature: make([]byte, 64),
			AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64),
		}
		if err := dev.Save(ctx); err != nil {
			t.Fatal("device save")
		}
	}
	return loadInbound(t, s, id)
}

func loadInbound(t *testing.T, s *sqlstore.Container, id types.JID) *Client {
	t.Helper()
	dev, err := s.GetDevice(t.Context(), id)
	if err != nil || dev == nil {
		t.Fatal("device reload")
	}
	c := NewClient(dev, nil)
	t.Cleanup(c.Disconnect)
	c.SynchronousAck = true
	c.EnableDecryptedEventBuffer = true
	c.ManualHistorySyncDownload = true
	c.DisableManualHistorySyncReceipt = true
	c.EnableAutoReconnect = false
	c.DisableLoginAutoReconnect = true
	c.lastDecryptedBufferClear = time.Now()
	return c
}

type inbound struct {
	node waBinary.Node
	hash [32]byte
}

// Seed the SDK's real decryption transaction with known fixture plaintext.
// Replay exercises its buffered DM path, not Signal cryptography or live delivery.
func bufferMessage(t *testing.T, c *Client, history bool) inbound {
	t.Helper()
	from := types.NewJID("456", types.HiddenUserServer)
	now := time.Now()
	attrs := waBinary.Attrs{"id": "source-one", "from": from, "t": strconv.FormatInt(now.Unix(), 10)}
	msg := &waE2E.Message{Conversation: new("fixture")}
	if history {
		from = c.Store.GetLID()
		attrs["from"] = from
		attrs["category"] = "peer"
		attrs["type"] = "peer_msg"
		msg = &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type:                    waE2E.ProtocolMessage_HISTORY_SYNC_NOTIFICATION.Enum(),
			HistorySyncNotification: &waE2E.HistorySyncNotification{},
		}}
	}
	body, err := proto.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	ciphertext := pbSerializer.SignalMessage.Serialize(&protocol.SignalMessageStructure{
		Version:    protocol.CurrentVersion,
		RatchetKey: append([]byte{5}, c.Store.IdentityKey.Pub[:]...),
		CipherText: []byte("fixture"), Mac: make([]byte, 8),
	})
	_, hash, err := c.bufferedDecrypt(t.Context(), ciphertext, now, func(context.Context) ([]byte, error) { return padMessage(body), nil }, "normal", from.String())
	if err != nil {
		t.Fatal(err)
	}
	enc := waBinary.Node{Tag: "enc", Attrs: waBinary.Attrs{"type": "msg", "v": "2"}, Content: ciphertext}
	node := waBinary.Node{Tag: "message", Attrs: attrs, Content: []waBinary.Node{enc}}
	return inbound{node, hash}
}

func assertAdmission(t *testing.T, db *pgx.Conn, c *Client, src inbound, count int, buffered bool) {
	t.Helper()
	var jobs int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM jobs").Scan(&jobs); err != nil || jobs != count {
		t.Fatalf("jobs=%d want=%d: %v", jobs, count, err)
	}
	entry, err := c.Store.EventBuffer.GetBufferedEvent(t.Context(), src.hash)
	if err != nil || entry == nil || (entry.Plaintext != nil) != buffered {
		t.Fatalf("expected retained plaintext=%t: %v", buffered, err)
	}
}

func TestInboundAdmission(t *testing.T) {
	ctx := t.Context()
	device, _ := probeSchema(t)
	dsn, db := bridgeJournal(t)
	c := inboundClient(t, device, true)
	src := bufferMessage(t, c, false)
	s := openJournal(t, dsn)
	if _, err := db.Exec(ctx, `ALTER TABLE jobs ADD CONSTRAINT fail_probe CHECK (false)`); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"refused", "recovered", "duplicate"} {
		c = inboundClient(t, device, false)
		p := attach(t, c)
		calls := 0
		c.AddEventHandlerWithSuccessStatus(func(raw any) bool {
			m, ok := raw.(*events.Message)
			if !ok || m.Message.GetConversation() != "fixture" {
				return false
			}
			calls++
			_, err := s.Admit(ctx, &delivery.Event{AccountID: "fixture-account", Dedup: m.Info.ID, Kind: "probe", Stream: "fixture", Payload: json.RawMessage(`{"text":"fixture"}`)}, nil)
			return err == nil
		})
		c.handleEncryptedMessage(ctx, &src.node)
		if phase == "refused" {
			assertAdmission(t, db, c, src, 0, true)
			if _, err := db.Exec(ctx, `ALTER TABLE jobs DROP CONSTRAINT fail_probe`); err != nil {
				t.Fatal(err)
			}
		} else {
			checkFirstReceipt(t, readFrame(t, p), string(types.ReceiptTypeInactive), "source-one")
			assertAdmission(t, db, c, src, 1, false)
		}
		if (phase == "duplicate" && calls != 0) || (phase != "duplicate" && calls != 1) {
			t.Fatalf("%s callbacks=%d", phase, calls)
		}
		requireQuiet(t, c, observe(t, p))
	}
}

// History notifications also pass through handleProtocolMessage, separately
// from the normal message receipt and automatic history download/receipt.
// Negative control: the callback alone is still too late without the inbox.
func TestInboundPeerHistoryWithoutInbox(t *testing.T) {
	device, _ := probeSchema(t)
	dsn, db := bridgeJournal(t)
	s := openJournal(t, dsn)
	c := inboundClient(t, device, true)
	src := bufferMessage(t, c, true)
	p := attach(t, c)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `ALTER TABLE jobs ADD CONSTRAINT fail_probe CHECK (false)`); err != nil {
		t.Fatal(err)
	}
	next := observe(t, p)
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	c.AddEventHandlerWithSuccessStatus(func(raw any) bool {
		msg, ok := raw.(*events.Message)
		if !ok || msg.RawMessage.GetProtocolMessage().GetHistorySyncNotification() == nil {
			return false
		}
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
			return false
		}
		_, err := s.Admit(ctx, &delivery.Event{AccountID: "fixture-account", Dedup: msg.Info.ID, Kind: "probe-history", Stream: "fixture", Payload: json.RawMessage(`{"type":"notification"}`)}, nil)
		return err == nil
	})
	go func() { defer close(done); c.handleEncryptedMessage(ctx, &src.node) }()
	select {
	case <-entered:
	case <-done:
		t.Fatal("history callback not invoked")
	case <-time.After(3 * time.Second):
		t.Fatal("callback timeout")
	}
	var early *observation
	select {
	case got := <-next:
		early = &got
	case <-time.After(time.Second):
	}
	close(release)
	<-done
	assertAdmission(t, db, c, src, 0, true)
	if len(c.historySyncNotifications) != 0 {
		t.Fatal("unexpected automatic history download")
	}
	if early == nil || early.err != nil || len(early.data) == 0 {
		t.Fatal("expected the legacy pre-admission peer receipt")
	}
	requireQuiet(t, c, observe(t, p))
	checkFirstReceipt(t, early.data, string(types.ReceiptTypePeerMsg), "source-one")
}

// Only the first frame from attach's deterministic loopback transport. The
// synthetic handshake has no key material from an actual device or session.
func checkFirstReceipt(t *testing.T, data []byte, want, id string) *waBinary.Node {
	t.Helper()
	pattern := []byte(socket.NoiseStartPattern)
	key, err := hkdf.Key(sha256.New, nil, pattern, "", 32)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) <= socket.FrameLengthSize {
		t.Fatal("short synthetic frame")
	}
	plain, err := aead.Open(nil, make([]byte, aead.NonceSize()), data[socket.FrameLengthSize:], nil)
	if err != nil {
		t.Fatal(err)
	}
	unpacked, err := waBinary.Unpack(plain)
	if err != nil {
		t.Fatal(err)
	}
	n, err := waBinary.Unmarshal(unpacked)
	if err != nil {
		t.Fatal(err)
	}
	if n.Tag != "receipt" || n.Attrs["type"] != want || n.Attrs["id"] != id {
		t.Fatalf("unexpected synthetic frame: %s, type %v", n.Tag, n.Attrs["type"])
	}
	return n
}
