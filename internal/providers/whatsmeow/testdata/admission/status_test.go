package whatsmeow

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	hs "go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// Deliberately narrow incoming text fixture, not a Status listing or a
// production policy for mixed pages, expired posts, aliases or media.
func fixtureStatusPost(post *waWeb.WebMessageInfo) bool {
	k := post.GetKey()
	if k.GetRemoteJID() != types.StatusBroadcastJID.String() || k.FromMe == nil || k.GetFromMe() || k.GetID() == "" || int64(post.GetMessageTimestamp()) <= 0 || post.GetMessage().GetConversation() == "" {
		return false
	}
	author := post.GetParticipant()
	if author == "" {
		author = k.GetParticipant()
	} else if k.GetParticipant() != "" && k.GetParticipant() != author {
		return false
	}
	jid, err := types.ParseJID(author)
	return err == nil && jid.User != "" && jid.String() == author && jid == jid.ToNonAD() && (jid.Server == types.HiddenUserServer || jid.Server == types.DefaultUserServer)
}

func statusFixturePage() *hs.HistorySync {
	a, b := demandRow(1), demandRow(3)
	for _, post := range []*waWeb.WebMessageInfo{a, b} {
		post.Key.RemoteJID = proto.String(types.StatusBroadcastJID.String())
	}
	a.Key.Participant = proto.String("789@lid")
	b.Participant = proto.String("654@s.whatsapp.net")
	return &hs.HistorySync{SyncType: hs.HistorySync_INITIAL_STATUS_V3.Enum(), ChunkOrder: proto.Uint32(7), StatusV3Messages: []*waWeb.WebMessageInfo{a, b}}
}

func TestInboxStatusBootstrap(t *testing.T) {
	ctx := t.Context()
	want := statusFixturePage()
	n, body := historyMedia(t, compressedPage(t, want))
	n.SyncType = waE2E.HistorySyncType_INITIAL_STATUS_V3.Enum()
	requests := serveHistory(t, n, func(w http.ResponseWriter) { w.Write(body) })
	device, bridge, db := stageNotification(t, n)
	if requests.Load() != 0 {
		t.Fatal("automatic download")
	}
	job, err := openJournal(t, bridge).Claim(ctx, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	p := openPageProbe(t, device, db)
	peer := attach(t, p.client)
	next := observe(t, peer)
	for range 2 {
		got, err := p.recoverPage(ctx, job, nil)
		if err != nil || !proto.Equal(got, want) || requests.Load() != 1 {
			t.Fatal("expected one authenticated download and local replay", err, requests.Load())
		}
		for i, post := range got.StatusV3Messages {
			event, err := p.client.ParseWebMessage(types.EmptyJID, post)
			if err != nil {
				t.Fatal(err)
			}
			info := event.Info
			if info.Chat != types.StatusBroadcastJID || info.IsFromMe || info.Sender.String() != []string{"789@lid", "654@s.whatsapp.net"}[i] || info.ID != post.Key.GetID() || info.Timestamp.Unix() != int64(post.GetMessageTimestamp()) || !proto.Equal(event.Message, post.Message) {
				t.Fatal("status attribution changed")
			}
		}
	}
	requireQuiet(t, p.client, next)
}

func TestInboxStatusBootstrapRefusal(t *testing.T) {
	for name, alter := range map[string]func(*hs.HistorySync){
		"wrong type":         func(p *hs.HistorySync) { p.SyncType = hs.HistorySync_RECENT.Enum() },
		"empty":              func(p *hs.HistorySync) { p.StatusV3Messages = nil },
		"mixed":              func(p *hs.HistorySync) { p.Conversations = recentPage().Conversations },
		"chat":               func(p *hs.HistorySync) { p.StatusV3Messages[1].Key.RemoteJID = proto.String("654@s.whatsapp.net") },
		"self":               func(p *hs.HistorySync) { p.StatusV3Messages[1].Key.FromMe = proto.Bool(true) },
		"unknown direction":  func(p *hs.HistorySync) { p.StatusV3Messages[1].Key.FromMe = nil },
		"missing author":     func(p *hs.HistorySync) { p.StatusV3Messages[1].Participant = nil },
		"conflicting author": func(p *hs.HistorySync) { p.StatusV3Messages[1].Key.Participant = proto.String("789@lid") },
		"missing time":       func(p *hs.HistorySync) { p.StatusV3Messages[1].MessageTimestamp = nil },
	} {
		t.Run(name, func(t *testing.T) {
			p := statusFixturePage()
			alter(p)
			data := compressedPage(t, p)
			n, _ := historyMedia(t, data)
			n.SyncType = waE2E.HistorySyncType_INITIAL_STATUS_V3.Enum()
			if got, err := decodeFixturePage(n, data); got != nil || !errors.Is(err, errEvidence) {
				t.Fatal("accepted disputed status page", err)
			}
		})
	}
}
