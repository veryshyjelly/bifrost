package postgres

import (
	"errors"
	"testing"
	"time"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/bridge"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	wm "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	native "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func boundFixture(t *testing.T, f *relayFixture) (*RuntimeLease, [32]byte) {
	t.Helper()
	ctx := t.Context()
	lease, err := f.store.AcquireRuntimeLease(ctx, "fixture-account")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lease.Close(ctx) })
	fp := [32]byte{2}
	if err = lease.BindDevice(ctx, fp); err != nil {
		t.Fatal(err)
	}
	return lease, fp
}
func TestNativeUpdatesThroughWorker(t *testing.T) {
	ctx := t.Context()
	rev := newRevocationFixture(t)
	n := rev.f.n
	f := n.f
	options := f.dispatchOptions
	options.NativeUpdates = true
	options.NativeText = true
	options.Extensions.Incoming = n.native.Incoming
	options.Extensions.WhatsApp = map[sdk.WebhookEvent]delivery.Handler{sdk.EventMessageEdited: rev.f.edits.WhatsApp, sdk.EventMessageRevoked: rev.s.Incoming}
	var err error
	f.dispatcher, err = bridge.New(f.store, f.service, f.whatsapp, options)
	if err != nil {
		t.Fatal(err)
	}
	lease, fp := boundFixture(t, f)
	self := types.NewJID("12025550999", types.DefaultUserServer)
	chat := types.NewJID("peer", types.GroupServer)
	sender := types.NewJID("12025550124", types.DefaultUserServer)
	info := types.MessageInfo{ID: "original", Timestamp: time.Now(), MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsGroup: true}}
	src, err := wm.Text(&events.Message{Info: info, Message: &waE2E.Message{Conversation: proto.String("original")}}, self, types.EmptyJID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lease.AdmitNativeText(ctx, fp, "fixture-session", src); err != nil {
		t.Fatal(err)
	}
	var key string
	if err = f.store.pool.QueryRow(ctx, "SELECT dedup FROM jobs WHERE dedup LIKE 'wm:%'").Scan(&key); err != nil {
		t.Fatal(err)
	}
	if r := f.dispatch(t, key, "wa"); r.State != delivery.Done {
		t.Fatal(r)
	}
	cli := &native.Client{}
	for _, id := range []string{"edit1", "edit2", "revoke"} {
		info.ID = id
		info.Edit = types.EditAttributeMessageEdit
		m := cli.BuildEdit(chat, "original", &waE2E.Message{Conversation: proto.String(id)})
		if id == "revoke" {
			info.Edit = types.EditAttributeSenderRevoke
			m = cli.BuildRevoke(chat, types.EmptyJID, "original")
		}
		u, err := wm.Update((&events.Message{Info: info, RawMessage: m}).UnwrapRaw(), self, types.EmptyJID)
		if err != nil {
			t.Fatal(id, err)
		}
		admit := func(u identity.NativeUpdate) (bool, error) {
			return lease.AdmitNativeUpdate(ctx, fp, "fixture-session", u)
		}
		bad := u
		bad.Sender = "12025550125@c.us"
		bad.Author = bad.Sender
		if _, err = admit(bad); !errors.Is(err, identity.ErrConflict) {
			t.Fatal("wrong author", err)
		}
		for _, want := range []bool{true, false} {
			if inserted, err := admit(u); err != nil || inserted != want {
				t.Fatal(id, inserted, err)
			}
		}
		if id != "revoke" {
			bad = u
			bad.Body = "changed"
			if _, err = admit(bad); !errors.Is(err, identity.ErrConflict) {
				t.Fatal("conflicting replay", err)
			}
		}
		event, err := u.Job("fixture-account", "fixture-session", chat.String(), "original")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.store.Admit(ctx, &event, nil); !errors.Is(err, delivery.ErrInvalid) {
			t.Fatal("ordinary ingress accepted native key")
		}
		if r := f.dispatch(t, event.Dedup, "wa"); r.State != delivery.Done {
			t.Fatal(id, r)
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.calls) < 3 || n.calls[1].Method != "editMessageText" || n.calls[2].Method != "editMessageText" {
		t.Fatal(n.calls)
	}
}

func TestPassiveNativeTextStatus(t *testing.T) {
	ctx := t.Context()
	s := newStatusFixture(t)
	f := s.n.f
	lease, fp := boundFixture(t, f)
	options := f.dispatchOptions
	options.NativeUpdates = true
	options.Extensions.WhatsApp = map[sdk.WebhookEvent]delivery.Handler{sdk.EventStatusReceived: s.s.Receive}
	var err error
	f.dispatcher, err = bridge.New(f.store, f.service, f.whatsapp, options)
	if err != nil {
		t.Fatal(err)
	}
	self := types.NewJID("12025550999", types.DefaultUserServer)
	for _, id := range []string{"expired", "current"} {
		posted := time.Now().Add(-time.Minute)
		if id == "expired" {
			posted = posted.Add(-24 * time.Hour)
		}
		info := types.MessageInfo{ID: id, Timestamp: posted, MessageSource: types.MessageSource{Chat: types.StatusBroadcastJID, Sender: types.NewJID("12025550124", types.DefaultUserServer), IsGroup: true}}
		e := &events.Message{Info: info, Message: &waE2E.Message{Conversation: proto.String(id)}}
		u, err := wm.TextStatus(e, self, types.EmptyJID)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []bool{true, false} {
			got, err := lease.AdmitNativeUpdate(ctx, fp, "fixture-session", u)
			if err != nil || got != want {
				t.Fatal(got, err)
			}
		}
		job, err := u.Job("fixture-account", "fixture-session", u.Chat, id)
		if err != nil {
			t.Fatal(err)
		}
		if r := f.dispatch(t, job.Dedup, "wa"); r.State != delivery.Done {
			t.Fatal(r)
		}
		s.n.mu.Lock()
		count := len(s.n.calls)
		s.n.mu.Unlock()
		if (count == 0) != (id == "expired") {
			t.Fatal(id, count)
		}
	}
	var count int
	if err = f.store.pool.QueryRow(ctx, "SELECT COUNT(*) FROM native_message_keys").Scan(&count); err != nil || count != 0 {
		t.Fatal("status entered read queue", count, err)
	}
}
