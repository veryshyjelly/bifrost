package postgres

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/bridge"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	wm "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	hs "go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

type interruptedStatus struct{ *RuntimeLease }

func (s interruptedStatus) AdmitNativeUpdate(ctx context.Context, fp [32]byte, session string, u identity.NativeUpdate) (bool, error) {
	if u.Stanza == "second" {
		return false, delivery.ErrLocalRetry
	}
	return s.RuntimeLease.AdmitNativeUpdate(ctx, fp, session, u)
}
func TestNativeStatusPageResumesAgainstLiveDelivery(t *testing.T) {
	ctx := t.Context()
	s := statusFixtureForMode(t, true)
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
	self := types.NewADJID("12025550999", 0, 2)
	author := types.NewJID("12025550124", types.DefaultUserServer)
	r := wm.Receiver{Store: interruptedStatus{lease}, Session: "fixture-session", Fingerprint: fp, Self: self}
	page := &hs.HistorySync{SyncType: hs.HistorySync_INITIAL_STATUS_V3.Enum()}
	var live []*events.Message
	for _, id := range []string{"first", "second"} {
		posted := time.Now().Add(-time.Minute).Unix()
		m := &waE2E.Message{Conversation: proto.String(id)}
		page.StatusV3Messages = append(page.StatusV3Messages, &waWeb.WebMessageInfo{Key: &waCommon.MessageKey{FromMe: proto.Bool(false), ID: proto.String(id), RemoteJID: proto.String("status@broadcast"), Participant: proto.String(author.String())}, MessageTimestamp: proto.Uint64(uint64(posted)), Message: m})
		live = append(live, &events.Message{Info: types.MessageInfo{ID: id, Timestamp: time.Unix(posted, 0), MessageSource: types.MessageSource{Chat: types.StatusBroadcastJID, Sender: author, IsGroup: true}}, Message: m})
	}
	raw, err := proto.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	z := zlib.NewWriter(&b)
	if _, err = z.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	n := &waE2E.HistorySyncNotification{SyncType: waE2E.HistorySyncType_INITIAL_STATUS_V3.Enum(), InitialHistBootstrapInlinePayload: b.Bytes()}
	sync := &events.Message{Info: types.MessageInfo{ID: "sync", Category: "peer", MessageSource: types.MessageSource{IsFromMe: true, Chat: self.ToNonAD(), Sender: self.ToNonAD()}}, Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_HISTORY_SYNC_NOTIFICATION.Enum(), HistorySyncNotification: n}}}
	sync.RawMessage = sync.Message
	if err = r.Admit(ctx, sync); !errors.Is(err, delivery.ErrLocalRetry) {
		t.Fatal(err)
	}
	r.Store = lease
	for _, msg := range []*events.Message{live[1], sync, live[0]} {
		if err = r.Admit(ctx, msg); err != nil {
			t.Fatal(err)
		}
	}
	for _, msg := range live {
		u, err := wm.TextStatus(msg, self, types.EmptyJID)
		if err != nil {
			t.Fatal(err)
		}
		job, err := u.Job("fixture-account", r.Session, u.Chat, u.Stanza)
		if err != nil {
			t.Fatal(err)
		}
		if report := f.dispatch(t, job.Dedup, "wa"); report.State != delivery.Done {
			t.Fatal(report)
		}
	}
	if err = r.Admit(ctx, sync); err != nil {
		t.Fatal(err)
	}
	var jobs, keys int
	if err = f.store.pool.QueryRow(ctx, `SELECT count(*),(SELECT count(*) FROM native_message_keys) FROM jobs WHERE stream='wa:status@broadcast'`).Scan(&jobs, &keys); err != nil || jobs != 2 || keys != 0 {
		t.Fatal(err, jobs, keys)
	}
	s.n.mu.Lock()
	defer s.n.mu.Unlock()
	calls := s.n.calls
	if len(calls) != 3 || calls[0].Method != "createForumTopic" || calls[1].Method != "sendMessage" || calls[2].Method != "sendMessage" || !strings.HasSuffix(calls[1].Text, ": first") || !strings.HasSuffix(calls[2].Text, ": second") {
		t.Fatal(s.n.calls)
	}
}

func TestNativeStatusAbsentPathKeepsCaption(t *testing.T) {
	ctx := t.Context()
	s := statusFixtureForMode(t, true)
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
	r := wm.Receiver{Store: lease, Session: s.c.Session, Fingerprint: fp, Self: types.NewADJID("12025550999", 0, 2)}
	v := &waE2E.VideoMessage{URL: proto.String("https://untrusted.invalid/video"), Caption: proto.String("Retain caption"), Mimetype: proto.String("video/mp4"), FileLength: proto.Uint64(10), MediaKey: bytes.Repeat([]byte{3}, 32), FileSHA256: bytes.Repeat([]byte{4}, 32), FileEncSHA256: bytes.Repeat([]byte{5}, 32)}
	e := &events.Message{Info: types.MessageInfo{ID: "missing", Timestamp: time.Now(), MessageSource: types.MessageSource{Sender: types.NewJID("12025550123", types.DefaultUserServer), Chat: types.StatusBroadcastJID, IsGroup: true}}, Message: &waE2E.Message{VideoMessage: v}}
	v.DirectPath = v.URL
	if r.Admit(ctx, e) == nil {
		t.Fatal("unsafe path accepted")
	}
	v.DirectPath = nil
	for range 2 {
		if err = r.Admit(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	var dedup string
	if err = f.store.pool.QueryRow(ctx, `SELECT dedup FROM jobs WHERE kind='wa' AND payload->'data'->>'mediaOmitted'='true' AND payload::text NOT LIKE '%untrusted%'`).Scan(&dedup); err != nil {
		t.Fatal(err)
	}
	if report := f.dispatch(t, dedup, "wa"); report.State != delivery.Done {
		t.Fatal(report)
	}
	s.n.mu.Lock()
	defer s.n.mu.Unlock()
	if s.n.reads != 0 || len(s.n.calls) != 2 || s.n.calls[1].Method != "sendMessage" || !strings.Contains(s.n.calls[1].Text, "Retain caption") || !strings.Contains(s.n.calls[1].Text, "unavailable") {
		t.Fatal("missing caption or unexpected retrieval")
	}
}
