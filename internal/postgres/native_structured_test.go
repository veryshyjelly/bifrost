package postgres

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	wm "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	sdk "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestNativeStructuredThroughWorker(t *testing.T) {
	ctx := t.Context()
	f := newRelayFixture(t, nil, true)
	f.dispatchOptions.NativeStructured = true
	n := newNativeFixture(t, f)
	f.route(t, "123@g.us", -100, 44)
	lease, err := f.store.AcquireRuntimeLease(ctx, "fixture-account")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close(ctx)
	fp := [32]byte{2}
	if err = lease.BindDevice(ctx, fp); err != nil {
		t.Fatal(err)
	}
	self := types.NewADJID("12025550999", 0, 2)
	src := types.MessageSource{Chat: types.NewJID("123", types.GroupServer), Sender: types.NewJID("12025550124", types.DefaultUserServer), IsGroup: true}
	poll := (&sdk.Client{}).BuildPollCreation("Time?", []string{"Now", "Later"}, 1)
	quoted := proto.CloneOf(poll.PollCreationMessage)
	quoted.ContextInfo = &waE2E.ContextInfo{StanzaID: proto.String("poll"), Participant: proto.String(src.Sender.String()), RemoteJID: proto.String(src.Chat.String()), MentionedJID: []string{"887766@lid"}}
	for _, tc := range []struct {
		id, method string
		msg        *waE2E.Message
	}{
		{"poll", "sendMessage", poll},
		{"poll5", "sendMessage", &waE2E.Message{PollCreationMessageV5: quoted, MessageContextInfo: poll.MessageContextInfo}},
		{"poll6", "sendMessage", &waE2E.Message{PollCreationMessageV6: quoted, MessageContextInfo: poll.MessageContextInfo}},
		{"place", "sendLocation", &waE2E.Message{LocationMessage: &waE2E.LocationMessage{DegreesLatitude: proto.Float64(0), DegreesLongitude: proto.Float64(15)}}},
		{"card", "sendContact", &waE2E.Message{ContactMessage: &waE2E.ContactMessage{Vcard: proto.String("BEGIN:VCARD\r\nVERSION:3.0\r\nFN:Example\r\nTEL:+12025550123\r\nEND:VCARD\r\n")}}},
	} {
		msg := &events.Message{Info: types.MessageInfo{ID: tc.id, Timestamp: time.Now(), MessageSource: src}, Message: tc.msg}
		input, err := wm.Structured(msg, self, types.EmptyJID)
		if err != nil {
			t.Fatal(tc.id, err)
		}
		if tc.id == "poll5" || tc.id == "poll6" {
			if input.Quote != "poll" || input.QuoteSender != "12025550124@c.us" || len(input.Mentions) != 1 || input.Mentions[0] != "887766@lid" {
				t.Fatal("lost poll quote or mention")
			}
		}
		for _, want := range []bool{true, false} {
			ok, err := lease.AdmitNativeStructured(ctx, fp, "fixture-session", input)
			if err != nil || ok != want {
				t.Fatal(tc.id, ok, err)
			}
		}
		if tc.id == "poll" {
			changed := input
			other := *input.Poll
			other.Name = "different"
			changed.Poll = &other
			if _, err := lease.AdmitNativeStructured(ctx, fp, "fixture-session", changed); err != identity.ErrConflict {
				t.Fatal("changed poll replay", err)
			}
		}
		var key string
		var raw []byte
		if err = f.store.pool.QueryRow(ctx, "SELECT dedup,payload FROM jobs WHERE kind='wa' AND payload->'data'->>'id'=$1", tc.id).Scan(&key, &raw); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(key, "wm:") || bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString(poll.MessageContextInfo.MessageSecret))) {
			t.Fatal("unsafe job")
		}
		if r := f.dispatch(t, key, "wa"); r.State != delivery.Done {
			t.Fatal(tc.id, r)
		}
		n.mu.Lock()
		calls := append([]nativeCall(nil), n.calls...)
		n.mu.Unlock()
		if len(calls) == 0 || calls[len(calls)-1].Method != tc.method {
			t.Fatal(tc.id, calls)
		}
		if strings.HasPrefix(tc.id, "poll") && !strings.Contains(calls[len(calls)-1].Text, "2. Later") {
			t.Fatal("poll choices lost")
		}
	}
}
