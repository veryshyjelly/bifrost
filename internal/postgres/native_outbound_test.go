package postgres

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"
	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/attachments"
	"github.com/veryshyjelly/bifrost/internal/bridge"
	"github.com/veryshyjelly/bifrost/internal/changes"
	"github.com/veryshyjelly/bifrost/internal/control"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/postgres/db"
	native "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	"github.com/veryshyjelly/bifrost/internal/relay"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

const (
	outboundSelf    = "12025550999@c.us"
	outboundSession = "fixture-session"
	outboundAccount = "fixture-account"
)

// Keep the SDK builders and PostgreSQL worker real; only replace the network.
type editTransport struct {
	*wm.Client
	chat    string
	uploads int
	result  error
	packets []*waE2E.Message
	ids     []string
}

func (*editTransport) IsLoggedIn() bool { return true }

func (*editTransport) IsConnected() bool { return true }

func (w *editTransport) SendMessage(_ context.Context, to types.JID, m *waE2E.Message, extra ...wm.SendRequestExtra) (wm.SendResponse, error) {
	if to.String() != w.chat || len(extra) != 1 || extra[0].ID == "" {
		return wm.SendResponse{}, delivery.ErrInvalid
	}
	w.ids = append(w.ids, extra[0].ID)
	w.packets = append(w.packets, m)
	return wm.SendResponse{ID: extra[0].ID, Timestamp: time.Now()}, w.result
}

type outgoingFixture struct {
	*relayFixture
	lease  *RuntimeLease
	wire   *editTransport
	sender *native.Sender
}

func newOutgoingFixture(t *testing.T, legacy bool) *outgoingFixture {
	t.Helper()
	ctx := t.Context()
	f := newRelayFixture(t, nil, true)
	prepareMentions(t, f)
	l, err := f.store.AcquireRuntimeLease(ctx, outboundAccount)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := l.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	if err := l.BindDevice(ctx, [32]byte{1}); err != nil {
		t.Fatal(err)
	}
	self := types.NewADJID("12025550999", 0, 2)
	wire := &editTransport{chat: mentionGroup, Client: &wm.Client{Store: &store.Device{ID: &self}}}
	sender, err := native.NewSender(ctx, outboundSession, func() error { return l.Check(ctx) }, wire, l)
	if err != nil {
		t.Fatal(err)
	}
	view := f.store.WithNativeSender(outboundAccount, outboundSession, outboundSelf)
	writes := view
	if legacy {
		// Model a previous native release: real stable send IDs and effects,
		// but no eager key binding. No row is deleted to simulate this.
		writes = f.store
		if _, err := f.store.queries.SaveSelfIdentity(ctx, db.SaveSelfIdentityParams{AccountID: outboundAccount, PersonID: outboundSelf}); err != nil {
			t.Fatal(err)
		}
	}
	f.service, err = relay.New(writes, f.routing, func(context.Context, string, string) (relay.Telegram, error) { return nil, delivery.ErrInvalid }, sender, relay.Options{SessionID: outboundSession, OwnerID: 123, ManagementChatID: -100})
	if err != nil {
		t.Fatal(err)
	}
	edits, err := changes.NewEdits(view, sender, func(context.Context, string, string) (changes.Telegram, error) { return nil, delivery.ErrInvalid }, f.mentionService, changes.Settings{Session: outboundSession, OwnerID: 123, Management: -100, NoticeTTL: 60})
	if err != nil {
		t.Fatal(err)
	}
	opts := f.dispatchOptions
	opts.NativeText, opts.NativeStructured, opts.NativeUpdates = true, true, true
	opts.Extensions.Telegram = edits.Telegram
	opts.Extensions.WhatsApp = map[sdk.WebhookEvent]delivery.Handler{sdk.EventMessageEdited: edits.WhatsApp}
	f.dispatcher, err = bridge.New(view, f.service, f.whatsapp, opts)
	if err != nil {
		t.Fatal(err)
	}
	return &outgoingFixture{f, l, wire, sender}
}

func (f *outgoingFixture) send(t *testing.T) string {
	t.Helper()
	if r := f.outgoing(t, "tg:master:1", "master", ownerText(7, -200, "Original")); r.State != delivery.Done || len(f.wire.packets) != 1 {
		t.Fatal(r, len(f.wire.packets))
	}
	return f.wire.ids[0]
}

func (f *outgoingFixture) edit(t *testing.T, body string) delivery.Report {
	t.Helper()
	m := ownerText(7, -200, body)
	m.EditDate = m.Date + 7
	if !admitPicker(t, f.relayFixture, "master", models.Update{ID: 2, EditedMessage: m}) {
		t.Fatal("webhook not admitted")
	}
	return f.dispatch(t, "tg:master:2", "tg")
}

func TestNativeOutboundWithoutSelfEcho(t *testing.T) {
	for _, old := range []bool{true, false} {
		t.Run(fmt.Sprintf("preUpgrade=%t", old), func(t *testing.T) {
			ctx := t.Context()
			f := newOutgoingFixture(t, old)
			id := f.send(t)
			if _, err := f.lease.NativeInteraction(ctx, outboundSession, "elsewhere@g.us", id); err != delivery.ErrIncomplete {
				t.Fatal("wrong chat", err)
			}
			if _, err := f.lease.NativeInteraction(ctx, "other-session", mentionGroup, id); err != delivery.ErrIncomplete {
				t.Fatal("wrong session", err)
			}
			if r := f.edit(t, "Edited ☀"); r.State != delivery.Done || len(f.wire.packets) != 2 {
				t.Fatal(r, len(f.wire.packets))
			}
			e := f.wire.packets[1].GetEditedMessage().GetMessage().GetProtocolMessage()
			if e.GetType() != waE2E.ProtocolMessage_MESSAGE_EDIT || e.GetKey().GetID() != id || e.GetKey().GetRemoteJID() != mentionGroup || !e.GetKey().GetFromMe() || f.wire.ids[1] == id || e.GetEditedMessage().GetExtendedTextMessage().GetText() != "Edited ☀" {
				t.Fatal("wrong native edit")
			}
			reply := ownerText(8, -200, "Next")
			reply.ReplyToMessage = &models.Message{ID: 7}
			if r := f.outgoing(t, "tg:master:3", "master", reply); r.State != delivery.Done || len(f.wire.packets) != 3 {
				t.Fatal(r)
			}
			ci := f.wire.packets[2].GetExtendedTextMessage().GetContextInfo()
			if ci.GetStanzaID() != id || ci.GetParticipant() != "12025550999@s.whatsapp.net" || ci.GetQuotedMessage().GetConversation() != "Edited ☀" {
				t.Fatal("incorrect quote after edit")
			}
			if err := f.sender.React(ctx, outboundSession, sdk.ReactMessageRequest{ChatID: mentionGroup, MessageID: id, Emoji: "👍"}); err != nil || f.wire.packets[3].GetReactionMessage().GetKey().GetID() != id {
				t.Fatal("reaction", err)
			}
			all := true
			if err := f.sender.DeleteMessage(ctx, outboundSession, sdk.DeleteMessageRequest{ChatID: mentionGroup, MessageID: id, ForEveryone: &all}); err != nil || f.wire.packets[4].GetProtocolMessage().GetKey().GetID() != id {
				t.Fatal("delete target", err)
			}
			u := identity.NativeUpdate{NativeText: identity.NativeText{Chat: mentionGroup, Self: outboundSelf, Sender: outboundSelf, Own: true, Timestamp: time.Now().Unix(), Stanza: f.wire.ids[1], Body: "Edited ☀"}, Event: sdk.EventMessageEdited, Target: id, Author: outboundSelf}
			for _, first := range []bool{true, false} {
				if ok, err := f.lease.AdmitNativeUpdate(ctx, [32]byte{1}, outboundSession, u); err != nil || ok != first {
					t.Fatal("edit echo", ok, err)
				}
			}
			event, err := u.Job(outboundAccount, outboundSession, mentionGroup, id)
			if err != nil {
				t.Fatal(err)
			}
			if r := f.dispatch(t, event.Dedup, "wa"); r.State != delivery.Done {
				t.Fatal(r)
			}
			var keys int
			var receiptOK bool
			if err := f.store.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM native_message_keys WHERE stanza_id=$1 AND from_me AND sender_id=$2), m.receipt=e.result AND m.whatsapp_message_id=$1 AND e.state='done' AND e.request->>'text'='Original' FROM message_mappings m JOIN effects e ON e.account_id=m.account_id AND e.effect_key=m.plan_key WHERE m.telegram_message_id=7`, id, outboundSelf).Scan(&keys, &receiptOK); err != nil || !receiptOK || keys != boolInt(!old) {
				t.Fatal(keys, receiptOK, err)
			}
			self := u.NativeText
			self.Stanza, self.Body = id, "Original"
			if ok, err := f.lease.AdmitNativeText(ctx, [32]byte{1}, outboundSession, self); ok || err != nil {
				t.Fatal("late echo", ok, err)
			}
		})
	}
}

func TestNativeEditRefusedOrUncertain(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		state   delivery.State
		effect  string
		notices int
	}{
		{"refused", fmt.Errorf("%w 403", wm.ErrServerReturnedError), delivery.Done, "discarded", 1},
		{"lost", context.DeadlineExceeded, delivery.Uncertain, "uncertain", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newOutgoingFixture(t, false)
			id := f.send(t)
			f.wire.result = tc.err
			if r := f.edit(t, "Edit"); r.State != tc.state || len(f.wire.packets) != 2 {
				t.Fatal(r, len(f.wire.packets))
			}
			var state string
			var notices int
			if err := f.store.pool.QueryRow(t.Context(), `SELECT state,(SELECT count(*) FROM jobs WHERE kind='control-notice') FROM effects WHERE effect_key='tg:master:2:change:0'`).Scan(&state, &notices); err != nil || state != tc.effect || notices != tc.notices {
				t.Fatal(err, state, notices)
			}
			q, err := f.lease.NativeQuote(t.Context(), outboundSession, mentionGroup, id)
			if err != nil || q.Body != "Original" {
				t.Fatal("unconfirmed edit replaced preview", err)
			}
			if tc.state == delivery.Done {
				f.wire.result = nil
				if r := f.outgoing(t, "tg:master:3", "master", ownerText(8, -200, "Next")); r.State != delivery.Done {
					t.Fatal(r)
				}
			}
		})
	}
}

func TestNativeOutboundConflictsDoNotSend(t *testing.T) {
	ctx := t.Context()
	f := newOutgoingFixture(t, true)
	id := f.send(t)
	if _, err := f.store.queries.BindNativeMessage(ctx, db.BindNativeMessageParams{AccountID: outboundAccount, WhatsappChat: mentionGroup, SenderID: mentionBob, StanzaID: id, MessageID: id}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.sender.Edit(ctx, outboundSession, sdk.EditMessageRequest{ChatID: mentionGroup, MessageID: id, Body: "new"}); !errors.Is(err, identity.ErrConflict) || len(f.wire.packets) != 1 {
		t.Fatal(err)
	}
}

func TestNativeOutboundRollbackAndReceiptRecovery(t *testing.T) {
	ctx := t.Context()
	f := newOutgoingFixture(t, false)
	// Fail after inserting the mapping. A retry should only reconcile the
	// already-confirmed effect, not issue another SendMessage.
	_, err := f.store.pool.Exec(ctx, `CREATE FUNCTION fail_outbound_key() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN RAISE EXCEPTION 'injected write failure'; END $$;
	CREATE TRIGGER fail_outbound_key BEFORE INSERT ON native_message_keys FOR EACH ROW EXECUTE FUNCTION fail_outbound_key()`)
	if err != nil {
		t.Fatal(err)
	}
	if !admitPicker(t, f.relayFixture, "master", models.Update{ID: 1, Message: ownerText(7, -200, "Original")}) {
		t.Fatal("missing source")
	}
	r := f.dispatch(t, "tg:master:1", "tg")
	if r.State != delivery.Pending || len(f.wire.packets) != 1 {
		t.Fatal(r, len(f.wire.packets))
	}
	if _, found, err := f.store.TelegramMapping(ctx, outboundAccount, "master", -200, 7); err != nil || found {
		t.Fatal("partial mapping committed", err)
	}
	if _, err = f.store.pool.Exec(ctx, `DROP TRIGGER fail_outbound_key ON native_message_keys;
	UPDATE jobs SET due=clock_timestamp() WHERE dedup='tg:master:1'`); err != nil {
		t.Fatal(err)
	}
	if r := f.dispatch(t, "tg:master:1", "tg"); r.State != delivery.Done || len(f.wire.packets) != 1 {
		t.Fatal(r, len(f.wire.packets))
	}
	if r := f.edit(t, "after retry"); r.State != delivery.Done || len(f.wire.packets) != 2 {
		t.Fatal(r, len(f.wire.packets))
	}
}

func (w *editTransport) Upload(_ context.Context, data []byte, kind wm.MediaType) (wm.UploadResponse, error) {
	w.uploads++
	if kind != wm.MediaDocument {
		return wm.UploadResponse{}, delivery.ErrInvalid
	}
	digest := sha256.Sum256(data)
	return wm.UploadResponse{URL: "https://fixture.invalid/file", DirectPath: "/fixture", MediaKey: make([]byte, 32), FileEncSHA256: make([]byte, 32), FileSHA256: digest[:], FileLength: uint64(len(data))}, nil
}

func TestNativeOutboundDocumentCaptionClearsWithoutUploadingAgain(t *testing.T) {
	ctx := t.Context()
	f := newOutgoingFixture(t, false)
	// Reuse only the Telegram file endpoint; route the document itself
	// through the native provider rather than the gateway fixture.
	dispatcher := f.dispatcher
	n := newNativeFixture(t, f.relayFixture)
	f.dispatcher = dispatcher
	view := f.store.WithNativeSender(outboundAccount, outboundSession, outboundSelf)
	sources, err := attachments.NewSources(n.assets, n.waClient, func(context.Context, string, string) (attachments.Telegram, error) { return n.tgClients["master"], nil }, outboundSession, t.TempDir(), 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	codec, err := attachments.NewCodec(n.assets, attachments.CodecOptions{})
	if err != nil {
		t.Fatal(err)
	}
	replies, err := control.New(view, f.replyClients, -100)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := relay.NewOutbound(view, f.sender, n.assets, sources, codec, replies, relay.Options{SessionID: outboundSession, OwnerID: 123, ManagementChatID: -100, Mentions: f.mentionService})
	if err != nil {
		t.Fatal(err)
	}
	m := ownerText(7, -200, "")
	m.Caption = "initial caption"
	m.Document = &models.Document{FileID: "fixture-file", FileUniqueID: "fixture-unique", FileName: "fixture.png", MimeType: "image/png"}
	u := models.Update{ID: 1, Message: m}
	if !admitPicker(t, f.relayFixture, "master", u) {
		t.Fatal("missing document")
	}
	var job int64
	if err := f.store.pool.QueryRow(ctx, `SELECT id FROM jobs WHERE dedup='tg:master:1'`).Scan(&job); err != nil {
		t.Fatal(err)
	}
	r := f.run(t, job, "tg", func(ctx context.Context, j delivery.Job, e *delivery.Effects) error {
		return svc.Handle(ctx, j, e, "master", &u)
	})
	if r.State != delivery.Done || len(f.wire.packets) != 1 || f.wire.packets[0].GetDocumentMessage().GetCaption() != m.Caption {
		t.Fatal(r)
	}
	m.EditDate = m.Date + 10
	m.Caption = ""
	if !admitPicker(t, f.relayFixture, "master", models.Update{ID: 2, EditedMessage: m}) {
		t.Fatal("missing edit")
	}
	r = f.dispatch(t, "tg:master:2", "tg")
	if r.State != delivery.Done || len(f.wire.packets) != 2 || f.wire.uploads != 1 {
		t.Fatal(r, f.wire.uploads)
	}
	e := f.wire.packets[1].GetEditedMessage().GetMessage().GetProtocolMessage()
	doc := e.GetEditedMessage().GetDocumentMessage()
	if e.GetKey().GetID() != f.wire.ids[0] || doc == nil || doc.Caption == nil || *doc.Caption != "" || doc.GetDirectPath() != "" || len(doc.GetMediaKey()) != 0 {
		t.Fatal("not an explicit in-place caption clear")
	}
	q, err := f.lease.NativeQuote(ctx, outboundSession, mentionGroup, f.wire.ids[0])
	if err != nil || q.Body != "" || q.Kind != sdk.MsgDocument || q.Media == nil || q.Media.Data != "" {
		t.Fatal("missing redacted preview after caption clear", err)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.fileReads != 1 || len(n.sends) != 0 {
		t.Fatal("unexpected file fetch or gateway send", n.fileReads, len(n.sends))
	}
}
