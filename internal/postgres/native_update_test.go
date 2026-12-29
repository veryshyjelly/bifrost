package postgres

import (
	"context"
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
	"go.mau.fi/whatsmeow/store"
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
		// A new envelope must neither revive an expired post nor age out a
		// current one before the worker sees the first admission.
		replay := u
		replay.Timestamp = time.Now().Unix()
		if id == "current" {
			replay.Timestamp -= 48 * 60 * 60
		}
		if inserted, err := lease.AdmitNativeUpdate(ctx, fp, "fixture-session", replay); err != nil || inserted {
			t.Fatal("redelivered Status", inserted, err)
		}
		if _, err := lease.AdmitNativeUpdate(ctx, fp, "other-session", replay); !errors.Is(err, identity.ErrConflict) {
			t.Fatal("changed Status session", err)
		}
		changed := replay
		changed.Body += " changed"
		if _, err := lease.AdmitNativeUpdate(ctx, fp, "fixture-session", changed); !errors.Is(err, identity.ErrConflict) {
			t.Fatal("changed Status text", err)
		}
		for _, ts := range []int64{0, identity.MaxNativeStatusSeconds + 1} {
			invalid := replay
			invalid.Timestamp = ts
			if _, err := lease.AdmitNativeUpdate(ctx, fp, "fixture-session", invalid); !errors.Is(err, delivery.ErrInvalid) {
				t.Fatal("invalid Status timestamp", err)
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

type nativeSecrets struct {
	store.MsgSecretStore
	key []byte
}

func (s nativeSecrets) GetMessageSecret(_ context.Context, chat, author types.JID, id string) ([]byte, types.JID, error) {
	if chat.String() != "peer@g.us" || id != "poll" || author.User != "12025550124" {
		return nil, types.EmptyJID, delivery.ErrInvalid
	}
	return s.key, author, nil
}
func TestIncomingNativeVoteThroughWorker(t *testing.T) {
	ctx := t.Context()
	pf := newPollFixture(t)
	n := pf.f.n
	f := n.f
	lease, fp := boundFixture(t, f)
	opts := f.dispatchOptions
	opts.NativeUpdates = true
	opts.NativeStructured = true
	opts.Extensions.Incoming = n.native.Incoming
	opts.Extensions.WhatsApp = map[sdk.WebhookEvent]delivery.Handler{sdk.EventPollVote: pf.s.Observe}
	var err error
	f.dispatcher, err = bridge.New(f.store, f.service, f.whatsapp, opts)
	if err != nil {
		t.Fatal(err)
	}
	self := types.NewJID("12025550999", types.DefaultUserServer)
	voter := types.NewJID("12025550123", types.DefaultUserServer)
	author := types.NewJID("12025550124", types.DefaultUserServer)
	info := types.MessageInfo{ID: "poll", Timestamp: time.Now(), MessageSource: types.MessageSource{Chat: types.NewJID("peer", types.GroupServer), Sender: author, IsGroup: true}}
	m := (&native.Client{}).BuildPollCreation("Pick", []string{"Keep spaces ", "Other"}, 1)
	src, err := wm.Structured(&events.Message{Info: info, Message: m}, self, types.EmptyJID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lease.AdmitNativeStructured(ctx, fp, "fixture-session", src); err != nil {
		t.Fatal(err)
	}
	var key string
	if err = f.store.pool.QueryRow(ctx, "SELECT dedup FROM jobs WHERE dedup LIKE 'wm:%'").Scan(&key); err != nil {
		t.Fatal(err)
	}
	if r := f.dispatch(t, key, "wa"); r.State != delivery.Done {
		t.Fatal(r)
	}
	keys := nativeSecrets{key: m.MessageContextInfo.MessageSecret}
	cli := &native.Client{Store: &store.Device{ID: &voter, MsgSecrets: keys}}
	receiver := &native.Client{Store: &store.Device{ID: &self, MsgSecrets: keys}}
	vote, err := cli.BuildPollVote(ctx, &info, []string{"Keep spaces "})
	if err != nil {
		t.Fatal(err)
	}
	info.ID = "vote"
	info.Sender = voter
	e := &events.Message{Info: info, Message: vote}
	update, err := wm.IncomingVote(ctx, receiver, e, self, types.EmptyJID)
	if err != nil {
		t.Fatal(err)
	}
	vote.PollUpdateMessage.Vote.EncPayload[0] ^= 1
	if _, err = wm.IncomingVote(ctx, receiver, e, self, types.EmptyJID); err == nil {
		t.Fatal("tampered vote accepted")
	}
	bad := update
	bad.VoteHashes = [][32]byte{{1}}
	if _, err = lease.AdmitNativeUpdate(ctx, fp, "fixture-session", bad); !errors.Is(err, identity.ErrConflict) {
		t.Fatal(err)
	}
	if _, err = lease.AdmitNativeUpdate(ctx, fp, "fixture-session", update); err != nil {
		t.Fatal(err)
	}
	event, err := update.Job("fixture-account", "fixture-session", update.Chat, update.Target)
	if err != nil {
		t.Fatal(err)
	}
	if r := f.dispatch(t, event.Dedup, "wa"); r.State != delivery.Done {
		t.Fatal(r)
	}
	var count int
	if err = f.store.pool.QueryRow(ctx, "SELECT count(*) FROM jobs WHERE kind='control-notice' AND payload::text LIKE '%Keep spaces %'").Scan(&count); err != nil || count == 0 {
		t.Fatal("missing attributed choice", count, err)
	}
}

func TestNativeUnmappedUpdatesDoNotBlockOrBind(t *testing.T) {
	ctx := t.Context()
	f := newReactionFixture(t).f.n.f
	lease, fp := boundFixture(t, f)
	u := identity.NativeUpdate{NativeText: identity.NativeText{Chat: "peer@g.us", Sender: "12025550123@c.us", Self: "12025550999@c.us", Stanza: "add", Timestamp: time.Now().Unix(), Body: "👍"}, Event: sdk.EventMessageReaction, Target: "older", Author: "12025550124@c.us"}
	admit := func() (bool, error) { return lease.AdmitNativeUpdate(ctx, fp, "fixture-session", u) }
	for _, id := range []string{"add", "add", "remove"} {
		u.Stanza = id
		if id == "remove" {
			u.Body = ""
		}
		if ok, err := admit(); err != nil || ok {
			t.Fatal("missing target", ok, err)
		}
	}
	savedSender := u.Sender
	u.Sender = "12345000000001@lid"
	u.SenderPhone = "12025550123"
	u.Author = u.Sender
	for _, event := range []string{sdk.EventMessageEdited, sdk.EventMessageRevoked, sdk.EventPollVote} {
		u.Event = event
		u.Stanza = "missing-" + event
		for range 2 {
			if ok, err := admit(); err != nil || ok {
				t.Fatal("missing target", event, ok, err)
			}
		}
	}
	u.Sender = savedSender
	u.SenderPhone = ""
	var count int
	if err := f.store.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM contact_aliases WHERE alias='12345000000001@lid')+(SELECT count(*) FROM jobs WHERE dedup LIKE 'wm:%')+(SELECT count(*) FROM native_message_keys WHERE stanza_id='older')`).Scan(&count); err != nil || count != 0 {
		t.Fatal("invented job or binding", count, err)
	}
	src := u.NativeText
	src.Stanza = "older"
	src.Body = "original"
	if ok, err := lease.AdmitNativeText(ctx, fp, "fixture-session", src); err != nil || !ok {
		t.Fatal("source blocked", ok, err)
	}
	u.Event = sdk.EventMessageReaction
	u.Author = "12025550124@c.us"
	if _, err := admit(); !errors.Is(err, identity.ErrConflict) {
		t.Fatal("ignored wrong author", err)
	}
}

func TestNativeReactionRemovalThroughWorker(t *testing.T) {
	ctx := t.Context()
	rf := newReactionFixture(t)
	n := rf.f.n
	f := n.f
	f.bind(t, "200", "12025550123@c.us")
	opts := f.dispatchOptions
	opts.NativeText = true
	opts.NativeUpdates = true
	opts.Extensions.Incoming = n.native.Incoming
	opts.Extensions.WhatsApp = map[sdk.WebhookEvent]delivery.Handler{sdk.EventMessageReaction: rf.s.Incoming}
	var err error
	f.dispatcher, err = bridge.New(f.store, f.service, f.whatsapp, opts)
	if err != nil {
		t.Fatal(err)
	}
	lease, fp := boundFixture(t, f)
	self := types.NewJID("12025550999", types.DefaultUserServer)
	chat := types.NewJID("peer", types.GroupServer)
	author := types.NewJID("12025550124", types.DefaultUserServer)
	r := wm.Receiver{Store: lease, Session: "fixture-session", Self: self, Fingerprint: fp}
	info := types.MessageInfo{ID: "source", Timestamp: time.Now(), MessageSource: types.MessageSource{Chat: chat, Sender: author, IsGroup: true}}
	send := func(m *waE2E.Message) {
		t.Helper()
		if err := r.Admit(ctx, &events.Message{Info: info, Message: m}); err != nil {
			t.Fatal(err)
		}
		var key string
		if err := f.store.pool.QueryRow(ctx, "SELECT dedup FROM jobs WHERE dedup LIKE 'wm:%' ORDER BY id DESC LIMIT 1").Scan(&key); err != nil {
			t.Fatal(err)
		}
		if report := f.dispatch(t, key, "wa"); report.State != delivery.Done {
			t.Fatal(report)
		}
	}
	send(&waE2E.Message{Conversation: proto.String("original")})
	info.Sender = types.NewJID("12025550123", types.DefaultUserServer)
	info.ID = "add"
	cli := &native.Client{}
	send(cli.BuildReaction(chat, author, "source", "👍"))
	info.ID = "remove"
	info.Edit = types.EditAttributeSenderRevoke
	send(cli.BuildReaction(chat, author, "source", ""))
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.calls) != 3 {
		t.Fatal(n.calls)
	}
	for i, emoji := range []string{"👍", ""} {
		call := n.calls[i+1]
		if call.Method != "setMessageReaction" || call.Bot != "200" || reactionEmoji(t, call) != emoji || call.MessageID != 2001 {
			t.Fatal(call)
		}
	}
}

func TestNativeReactionRetainsGatewayTarget(t *testing.T) {
	ctx := t.Context()
	s := testStore(t)
	const chat = "123456@g.us"
	const author = "12025550123@c.us"
	const original = "false_" + chat + "_older_" + author
	e := sourceEvent(t, "legacy", chat, map[string]any{"id": original, "author": author})
	admitSource(t, s, e)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rollback(tx)
	q := s.queries.WithTx(tx)
	d, err := directory(ctx, q, e.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	u := identity.NativeUpdate{NativeText: identity.NativeText{Chat: chat, Sender: "12025550124@c.us", Self: "12025550999@c.us", Stanza: "add", Timestamp: time.Now().Unix(), Body: "👍"}, Event: sdk.EventMessageReaction, Target: "older", Author: author}
	for _, want := range []bool{true, false} {
		if ok, err := enqueueNativeUpdate(ctx, q, d, e.AccountID, "fixture-session", chat, u); err != nil || ok != want {
			t.Fatal(ok, err)
		}
	}
	// Retained source evidence is not a confirmed absence, and cannot
	// enable new edit/revoke authority from peer-supplied data.
	u.Sender = author
	u.Event = sdk.EventMessageRevoked
	if ok, err := enqueueNativeUpdate(ctx, q, d, e.AccountID, "fixture-session", chat, u); ok || err != delivery.ErrIncomplete {
		t.Fatal("lost retained evidence", ok, err)
	}
	var id string
	var count int
	if err = tx.QueryRow(ctx, `SELECT payload->'data'->>'messageId',(SELECT count(*) FROM native_message_keys) FROM jobs WHERE dedup LIKE 'wm:%'`).Scan(&id, &count); err != nil || id != original || count != 0 {
		t.Fatal("retained target", id, count, err)
	}
}
