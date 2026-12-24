package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/veryshyjelly/bifrost/internal/config"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	native "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	wmstore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

type nativeRoundTrip struct {
	*wm.Client   // real SDK interaction builders; transport stays local
	original     atomic.Value
	edits        atomic.Int32
	store        *postgres.Store
	lease        *postgres.RuntimeLease
	timestamp    time.Time
	account      string
	generation   *native.Generation
	receiver     native.Receiver
	sends, reads atomic.Int32
}

func newNativeRoundTrip(t *testing.T, store *postgres.Store, c config.Runtime, prior *nativeRoundTrip) *nativeRoundTrip {
	t.Helper()
	ctx := t.Context()
	lease, err := store.AcquireRuntimeLease(ctx, c.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := lease.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	fp := [32]byte{1}
	timestamp := time.Now()
	if prior == nil {
		if err = lease.BindDevice(ctx, fp); err != nil {
			t.Fatal(err)
		}
	} else {
		timestamp = prior.timestamp
		if saved, err := lease.DeviceFingerprint(ctx); err != nil || saved != fp {
			t.Fatal("restart checkpoint", err)
		}
	}
	n := &nativeRoundTrip{store: store, lease: lease, timestamp: timestamp, account: c.AccountID, receiver: native.Receiver{Store: lease, Session: c.OpenWASession, Fingerprint: fp, Self: types.NewADJID("12025550999", 0, 2)}}
	check := func() error { return lease.Check(ctx) }
	self := n.receiver.Self
	n.Client = &wm.Client{Store: &wmstore.Device{ID: &self}}
	sender, err := native.NewSender(ctx, c.OpenWASession, check, n, lease)
	if err != nil {
		t.Fatal(err)
	}
	n.generation = &native.Generation{Sender: sender, Directory: &native.Directory{Session: c.OpenWASession, Check: check, Groups: n, Contacts: n}}
	return n
}
func (*nativeRoundTrip) IsConnected() bool { return true }
func (*nativeRoundTrip) IsLoggedIn() bool  { return true }
func (*nativeRoundTrip) GetGroupInfo(_ context.Context, j types.JID) (*types.GroupInfo, error) {
	return &types.GroupInfo{JID: j, GroupName: types.GroupName{Name: "Fixture group"}, Participants: []types.GroupParticipant{}}, nil
}
func (*nativeRoundTrip) GetContact(context.Context, types.JID) (types.ContactInfo, error) {
	return types.ContactInfo{Found: true, FullName: "Fixture"}, nil
}
func (n *nativeRoundTrip) SendMessage(_ context.Context, to types.JID, m *waE2E.Message, extra ...wm.SendRequestExtra) (wm.SendResponse, error) {
	if edit := m.GetEditedMessage().GetMessage().GetProtocolMessage(); edit != nil {
		n.edits.Add(1)
		k := edit.GetKey()
		if edit.GetType() != waE2E.ProtocolMessage_MESSAGE_EDIT || to.String() != "12345@g.us" || k.GetRemoteJID() != to.String() || !k.GetFromMe() || k.GetID() != n.original.Load() || len(extra) != 1 || extra[0].ID == "" || extra[0].ID == k.GetID() || edit.GetEditedMessage().GetExtendedTextMessage().GetText() != "Updated reply" {
			return wm.SendResponse{}, delivery.ErrInvalid
		}
		return wm.SendResponse{ID: extra[0].ID, Timestamp: time.Now()}, nil
	}
	n.sends.Add(1)
	text := m.GetExtendedTextMessage()
	ci := text.GetContextInfo()
	if to.String() != "12345@g.us" || len(extra) != 1 || extra[0].ID == "" || text.GetText() != "Owner reply" || ci.GetStanzaID() != "native-source" || ci.GetParticipant() != "12025550124@s.whatsapp.net" || ci.GetQuotedMessage().GetConversation() != "Buffered incoming message" {
		return wm.SendResponse{}, delivery.ErrInvalid
	}
	n.original.Store(extra[0].ID)
	return wm.SendResponse{ID: extra[0].ID, Timestamp: time.Now()}, nil
}
func (n *nativeRoundTrip) MarkRead(_ context.Context, ids []types.MessageID, _ time.Time, chat, author types.JID, _ ...types.ReceiptType) error {
	if chat.String() != "12345@g.us" || author.String() != "12025550124@s.whatsapp.net" || len(ids) != 1 || ids[0] != "native-source" {
		return delivery.ErrInvalid
	}
	n.reads.Add(1)
	return nil
}
func (n *nativeRoundTrip) incoming(t *testing.T) {
	t.Helper()
	msg := &events.Message{Info: types.MessageInfo{ID: "native-source", Timestamp: n.timestamp, MessageSource: types.MessageSource{IsGroup: true, Chat: types.NewJID("12345", types.GroupServer), Sender: types.NewADJID("12025550124", 0, 3)}}, Message: &waE2E.Message{Conversation: proto.String("Buffered incoming message")}}
	for range 2 {
		if err := n.receiver.Admit(t.Context(), msg); err != nil {
			t.Fatal(err)
		}
	}
}
func (n *nativeRoundTrip) reply(t *testing.T, callback, secret string, id int64, replay bool, wait func(func() bool)) {
	t.Helper()
	wait(func() bool {
		m, ok, err := n.store.TelegramMapping(t.Context(), n.account, "master", -100, id)
		return err == nil && ok && m.ThreadID == 44 && m.WhatsAppMessage == "native-source"
	})
	if n.reads.Load() != 0 || n.sends.Load() != 0 {
		t.Fatal("passive relay produced WhatsApp traffic")
	}
	body := fmt.Sprintf(`{"update_id":77,"message":{"message_id":88,"date":%d,"message_thread_id":44,"is_topic_message":true,"chat":{"id":-100,"type":"supergroup"},"from":{"id":123,"first_name":"Owner"},"reply_to_message":{"message_id":%d,"message_thread_id":44,"chat":{"id":-100,"type":"supergroup"},"from":{"id":999,"is_bot":true}},"text":"Owner reply"}}`, n.timestamp.Unix(), id)
	// Do not admit a synthetic own-message echo: linked clients do not get
	// one for every send. The confirmed send must be sufficient to edit.
	edit := fmt.Sprintf(`{"update_id":78,"edited_message":{"message_id":88,"date":%d,"edit_date":%d,"message_thread_id":44,"is_topic_message":true,"chat":{"id":-100,"type":"supergroup"},"from":{"id":123,"first_name":"Owner"},"text":"Updated reply"}}`, n.timestamp.Unix(), n.timestamp.Unix()+1)
	// A valid webhook secret authenticates the bot, not the Telegram user.
	nonOwner := strings.NewReplacer(`"update_id":77`, `"update_id":76`, `"message_id":88`, `"message_id":87`, `"id":123,`, `"id":124,`, `Owner reply`, `Not the owner`).Replace(body)
	for _, test := range []struct {
		token, payload string
		want           int
	}{
		{"invalid", body, http.StatusUnauthorized}, {secret, nonOwner, http.StatusOK}, {secret, body, http.StatusOK}, {secret, body, http.StatusOK},
		{secret, edit, http.StatusOK}, {secret, edit, http.StatusOK},
	} {
		req, err := http.NewRequestWithContext(t.Context(), "POST", callback+"/webhooks/telegram/master", strings.NewReader(test.payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Telegram-Bot-Api-Secret-Token", test.token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != test.want {
			t.Fatal("webhook", res.StatusCode)
		}
	}
	if !replay {
		wait(func() bool {
			p, found, err := n.store.ChangePlan(t.Context(), n.account, "tg:master:78")
			return err == nil && found && p.Complete && n.reads.Load() == 1
		})
		m, ok, err := n.store.TelegramMapping(t.Context(), n.account, "master", -100, 88)
		if err != nil || !ok || m.WhatsAppMessage != n.original.Load() || n.edits.Load() != 1 || n.sends.Load() != 1 {
			t.Fatal("edit did not preserve the original mapping", err, n.sends.Load(), n.edits.Load())
		}
	}
}
