package postgres

import (
	"context"
	"errors"
	"github.com/veryshyjelly/bifrost/internal/bridge"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	wm "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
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
