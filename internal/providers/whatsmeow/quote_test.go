package whatsmeow

import (
	"context"
	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"testing"
)

type quoteFixture struct {
	*packetClient
	target identity.NativeTarget
}

func (q *quoteFixture) NativeQuote(context.Context, string, string, string) (identity.NativeTarget, error) {
	return q.target, nil
}
func TestNativeNonTextReply(t *testing.T) {
	ctx := t.Context()
	f := &quoteFixture{packetClient: &packetClient{}, target: identity.NativeTarget{Stanza: "original", Sender: packetChat, Session: "s", Kind: sdk.MsgImage, Media: &sdk.ChatHistoryMedia{Mimetype: "image/png", SizeBytes: 100}}}
	s, err := NewSender(ctx, "s", func() error { return nil }, f, f)
	if err != nil {
		t.Fatal(err)
	}
	p := sdk.SendTextRequest{ChatID: packetChat, Text: "reply", QuotedMessageID: "photo"}
	if _, err := s.SendText(ctx, "s", p, "reply"); err != nil {
		t.Fatal(err)
	}
	ci := f.packet.GetExtendedTextMessage().GetContextInfo()
	img := ci.GetQuotedMessage().GetImageMessage()
	if ci.GetStanzaID() != "original" || ci.GetParticipant() != "12025550123@s.whatsapp.net" || img.GetMimetype() != "image/png" || img.GetFileLength() != 100 || img.GetDirectPath() != "" || len(img.GetMediaKey()) != 0 {
		t.Fatal("wrong quote context")
	}
	for _, kind := range []sdk.MessageType{sdk.MsgAudio, sdk.MsgVoice, sdk.MsgSticker, sdk.MsgDocument, sdk.MsgVideo} {
		f.target.Kind = kind
		q, err := quotedContent("s", f.target)
		if err != nil || !oneContent(q) {
			t.Fatal(kind, err)
		}
	}
	f.target.Media = nil
	f.target.Kind = sdk.MsgLocation
	f.target.Location = &sdk.MessageLocation{Latitude: 12, Longitude: 34}
	if q, err := quotedContent("s", f.target); err != nil || q.GetLocationMessage().GetDegreesLongitude() != 34 {
		t.Fatal(err)
	}
	f.target.Location = nil
	f.target.Kind = sdk.MsgPoll
	f.target.Poll = &sdk.ChatHistoryPoll{Name: "Question", Options: []string{"A", "B"}}
	if q, err := quotedContent("s", f.target); err != nil || len(q.GetPollCreationMessage().GetOptions()) != 2 || q.MessageContextInfo != nil {
		t.Fatal(err)
	}
	f.target.Session = "other"
	if _, err = s.SendText(ctx, "s", p, "foreign"); err != delivery.ErrIncomplete || f.attempts != 1 {
		t.Fatal("foreign quote sent", err)
	}
	f.target.Session = "s"
	f.target.Poll = nil
	if _, err = s.SendText(ctx, "s", p, "missing"); err != delivery.ErrIncomplete || f.attempts != 1 {
		t.Fatal("missing quote sent", err)
	}
}
