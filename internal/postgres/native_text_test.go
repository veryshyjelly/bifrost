package postgres

import (
	"context"
	"errors"
	"github.com/go-telegram/bot/models"
	"github.com/veryshyjelly/bifrost/internal/bridge"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	wm "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	"github.com/veryshyjelly/bifrost/internal/relay"
	sdk "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"strings"
	"testing"
	"time"
)

func TestNativeTextThroughWorker(t *testing.T) {
	f := newRelayFixture(t, nil, true)
	prepareMentions(t, f)
	ctx := t.Context()
	s := f.store
	f.dispatchOptions.NativeText = true
	var err error
	f.dispatcher, err = bridge.New(s, f.service, f.whatsapp, f.dispatchOptions)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := s.AcquireRuntimeLease(ctx, "fixture-account")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close(ctx)
	fp := [32]byte{1}
	if err = lease.BindDevice(ctx, fp); err != nil {
		t.Fatal(err)
	}
	msg := &events.Message{Info: types.MessageInfo{ID: "abc", Timestamp: time.Now(), MessageSource: types.MessageSource{Chat: types.NewJID("123", types.GroupServer), Sender: types.NewADJID("12025550124", 0, 3), IsGroup: true}}, Message: &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("😀 Hi @12025550123"), ContextInfo: &waE2E.ContextInfo{MentionedJID: []string{"12025550123@s.whatsapp.net"}}}}}
	n, err := wm.Text(msg, types.NewADJID("12025550999", 0, 2), types.EmptyJID)
	if err != nil {
		t.Fatal(err)
	}
	admit := func(ctx context.Context, n identity.NativeText) (bool, error) {
		return lease.AdmitNativeText(ctx, fp, "fixture-session", n)
	}
	stale, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = admit(stale, n); !errors.Is(err, ErrRuntimeLeaseLost) {
		t.Fatal(err)
	}
	if _, err = lease.AdmitNativeText(ctx, [32]byte{2}, "fixture-session", n); !errors.Is(err, ErrDeviceBinding) {
		t.Fatal(err)
	}
	if ok, err := admit(ctx, n); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := admit(ctx, n); ok || err != nil {
		t.Fatal(ok, err)
	}
	bad := n
	bad.Stanza = "reply"
	bad.Quote = "abc"
	bad.QuoteSender = mentionAlice
	if _, err := admit(ctx, bad); !errors.Is(err, identity.ErrConflict) {
		t.Fatal("bad quote", err)
	}
	var key string
	if err = s.pool.QueryRow(ctx, "SELECT dedup FROM jobs WHERE kind='wa'").Scan(&key); err != nil || !strings.HasPrefix(key, "wm:") {
		t.Fatal(err)
	}
	if r := f.dispatch(t, key, "wa"); r.State != delivery.Done {
		t.Fatal(r)
	}
	if len(f.tgCalls) != 1 || f.tgCalls[0].Text != "Bob: 😀 Hi @Alice" || !strings.Contains(f.tgCalls[0].Entities, `"text_mention"`) || f.reads.Load() != 0 {
		t.Fatal("unexpected relay", f.tgCalls)
	}
	replay := n
	replay.Timestamp += 5
	if ok, err := admit(ctx, replay); ok || err != nil {
		t.Fatal("redelivery after a confirmed send", ok, err)
	}
	replay.Sender = mentionAlice
	if ok, err := admit(ctx, replay); ok || !errors.Is(err, identity.ErrConflict) {
		t.Fatal("redelivery from another sender", ok, err)
	}
	wire := &textTransport{}
	sender, err := wm.NewSender(ctx, "fixture-session", func() error { return lease.Check(ctx) }, wire, lease)
	if err != nil {
		t.Fatal(err)
	}
	f.service, err = relay.New(s, f.routing, func(context.Context, string, string) (relay.Telegram, error) { return nil, delivery.ErrInvalid }, sender, relay.Options{SessionID: "fixture-session", OwnerID: 123, ManagementChatID: -100})
	if err != nil {
		t.Fatal(err)
	}
	reply := ownerText(7, -200, "Owner reply")
	reply.ReplyToMessage = &models.Message{ID: 1001}
	if r := f.outgoing(t, "tg:master:7", "master", reply); r.State != delivery.Done {
		t.Fatal(r)
	}
	ci := wire.sent.GetExtendedTextMessage().GetContextInfo()
	if wire.sends != 1 || wire.reads != 0 || ci.GetStanzaID() != "abc" || ci.GetParticipant() != "12025550124@s.whatsapp.net" || ci.GetQuotedMessage().GetConversation() != n.Body {
		t.Fatal("incorrect reply or synchronous read", wire.sends, wire.reads, ci)
	}
	var readID int64
	if err := s.pool.QueryRow(ctx, "SELECT id FROM jobs WHERE dedup='management:send:-200:7:read'").Scan(&readID); err != nil {
		t.Fatal(err)
	}
	if r := f.run(t, readID, "management", f.service.MarkRead); r.State != delivery.Done {
		t.Fatal(r)
	}
	if err := sender.MarkRead(ctx, "fixture-session", n.Chat); err != nil || wire.reads != 1 || wire.sends != 1 {
		t.Fatal("receipts repeated", err, wire.reads, wire.sends)
	}
	echo := n
	echo.Stanza = wire.id
	echo.Sender = n.Self
	echo.Own = true
	echo.Body = reply.Text
	if ok, err := admit(ctx, echo); ok || err != nil {
		t.Fatal("echo replay", ok, err)
	}
	for _, m := range []identity.NativeText{n, echo} {
		target, err := lease.NativeInteraction(ctx, "fixture-session", m.Chat, m.Stanza)
		if err != nil || target.Sender != m.Sender || target.Own != m.Own || target.Stanza != m.Stanza {
			t.Fatal(target, err)
		}
		if _, err = lease.NativeInteraction(ctx, "fixture-session", "other@g.us", m.Stanza); err != delivery.ErrIncomplete {
			t.Fatal(err)
		}
	}
	unknown := bad
	unknown.Quote = "future"
	if ok, err := admit(ctx, unknown); !ok || err != nil {
		t.Fatal(ok, err)
	}
	future := n
	future.Stanza = "future"
	if ok, err := admit(ctx, future); !ok || err != nil {
		t.Fatal("peer preempted source", ok, err)
	}
	if err = lease.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = admit(ctx, n); !errors.Is(err, ErrRuntimeLeaseLost) {
		t.Fatal(err)
	}
}

// A redelivery can arrive in a different encrypted envelope with a new
// transport timestamp. Keep the original source, sender evidence and job.
func TestNativeTextReplayPreservesFirstTimestamp(t *testing.T) {
	f := newRelayFixture(t, nil, true)
	ctx := t.Context()
	const account, session = "fixture-account", "fixture-session"
	fp := [32]byte{1}
	lease, err := f.store.AcquireRuntimeLease(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close(context.Background())
	if err := lease.BindDevice(ctx, fp); err != nil {
		t.Fatal(err)
	}
	n := identity.NativeText{
		Self: "12025550999@c.us", Chat: "123456789010@lid", Sender: "123456789010@lid",
		SenderPhone: "12025550124", Stanza: "same-id", Name: "Sender", Body: "one", Timestamp: 1700000000,
	}
	if ok, err := lease.AdmitNativeText(ctx, fp, session, n); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := lease.Close(ctx); err != nil {
		t.Fatal(err)
	}
	lease, err = f.store.AcquireRuntimeLease(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close(ctx)
	for _, shift := range []int64{-3, 1, 86400} {
		duplicate := n
		duplicate.Timestamp += shift
		if ok, err := lease.AdmitNativeText(ctx, fp, session, duplicate); err != nil || ok {
			t.Fatalf("redelivery with shift %d inserted=%v err=%v", shift, ok, err)
		}
	}
	other := n
	other.Timestamp++
	if ok, err := lease.AdmitNativeText(ctx, fp, "different-session", other); ok || !errors.Is(err, identity.ErrConflict) {
		t.Fatal("different session", ok, err)
	}
	other.Body = "different"
	if ok, err := lease.AdmitNativeText(ctx, fp, session, other); ok || !errors.Is(err, identity.ErrConflict) {
		t.Fatal("different content", ok, err)
	}
	other = n
	other.Timestamp = 0
	if ok, err := lease.AdmitNativeText(ctx, fp, session, other); ok || !errors.Is(err, delivery.ErrInvalid) {
		t.Fatal("missing timestamp", ok, err)
	}
	next := n
	next.Stanza = "successor"
	next.Body = "two"
	next.Timestamp++
	if ok, err := lease.AdmitNativeText(ctx, fp, session, next); err != nil || !ok {
		t.Fatal("next message", ok, err)
	}
	var count, sources int
	var first int64
	err = f.store.pool.QueryRow(ctx, `SELECT count(*),count(s.job_id),
  min((j.payload#>>'{data,timestamp}')::bigint) FILTER (WHERE s.payload->>'MessageID'=$2)
FROM jobs j LEFT JOIN whatsapp_sources s ON s.job_id=j.id AND s.account_id=j.account_id
WHERE j.account_id=$1 AND j.kind='wa'`, account, n.Stanza).Scan(&count, &sources, &first)
	if err != nil || count != 2 || sources != 2 || first != n.Timestamp {
		t.Fatal(count, sources, first, err)
	}
}

type textTransport struct {
	sent         *waE2E.Message
	id           string
	sends, reads int
}

func (*textTransport) IsConnected() bool { return true }
func (*textTransport) IsLoggedIn() bool  { return true }
func (w *textTransport) SendMessage(_ context.Context, to types.JID, m *waE2E.Message, extra ...sdk.SendRequestExtra) (sdk.SendResponse, error) {
	if to.String() != mentionGroup || len(extra) != 1 || extra[0].ID == "" {
		return sdk.SendResponse{}, delivery.ErrInvalid
	}
	w.sent = m
	w.id = extra[0].ID
	w.sends++
	return sdk.SendResponse{ID: w.id, Timestamp: time.Now()}, nil
}
func (w *textTransport) MarkRead(_ context.Context, ids []types.MessageID, _ time.Time, chat, author types.JID, _ ...types.ReceiptType) error {
	if chat.String() != mentionGroup || author.String() != "12025550124@s.whatsapp.net" || len(ids) != 1 || ids[0] != "abc" {
		return delivery.ErrInvalid
	}
	w.reads++
	return nil
}
