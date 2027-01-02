package whatsmeow

import (
	"context"
	"strings"
	"testing"
	"time"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

const packetChat = "12025550123@c.us"

type packetClient struct {
	fakeTransport
	packet   *waE2E.Message
	wireChat types.JID
}

func (c *packetClient) SendMessage(_ context.Context, to types.JID, m *waE2E.Message, extra ...wm.SendRequestExtra) (wm.SendResponse, error) {
	c.attempts++
	c.packet = m
	if to.String() != "12025550123@s.whatsapp.net" || c.result == "lost" {
		return wm.SendResponse{}, context.DeadlineExceeded
	}
	return wm.SendResponse{ID: extra[0].ID, Timestamp: time.Now(), Chat: c.wireChat}, nil
}
func (c *packetClient) NativeQuote(_ context.Context, _, chat, id string) (identity.NativeTarget, error) {
	if chat != packetChat || id != "legacy" {
		return identity.NativeTarget{}, delivery.ErrIncomplete
	}
	return identity.NativeTarget{Stanza: "original", Sender: chat, Body: "question"}, nil
}
func (*packetClient) BuildPollCreation(name string, options []string, n int) *waE2E.Message {
	return (&wm.Client{}).BuildPollCreation(name, options, n)
}
func TestStructuredPackets(t *testing.T) {
	ctx := t.Context()
	c := &packetClient{}
	s, err := NewSender(ctx, "session", func() error { return nil }, c, c)
	if err != nil {
		t.Fatal(err)
	}
	loc := sdk.SendLocationRequest{ChatID: packetChat, Latitude: -34.5, Longitude: 120, QuotedMessageID: "legacy"}
	r, err := s.SendLocation(ctx, "session", loc, "loc")
	if err != nil || r.MessageID != stanza("session", "loc") || c.packet.GetLocationMessage().GetContextInfo().GetStanzaID() != "original" || c.packet.GetLocationMessage().GetDegreesLatitude() != -34.5 {
		t.Fatal(err)
	}
	card := sdk.SendContactRequest{ChatID: packetChat, ContactName: "A;B,C", ContactNumber: "+12025550123"}
	if _, err = s.SendContact(ctx, "session", card, "card"); err != nil || !strings.Contains(c.packet.GetContactMessage().GetVcard(), `FN:A\;B\,C`) {
		t.Fatal(err)
	}
	card.ContactName = "a\r\nTEL:123"
	if _, err = s.SendContact(ctx, "session", card, "bad"); err != delivery.ErrInvalid {
		t.Fatal(err)
	}
	for _, multi := range []bool{false, true} {
		p := sdk.SendPollRequest{ChatID: packetChat, Name: "choose", Options: []string{"one", "two"}, AllowMultipleAnswers: &multi, QuotedMessageID: "legacy"}
		_, err = s.SendPoll(ctx, "session", p, "poll")
		poll := c.packet.GetPollCreationMessage()
		if err != nil || poll.GetContextInfo().GetStanzaID() != "original" || (poll.GetSelectableOptionsCount() == 0) != multi || len(c.packet.GetMessageContextInfo().GetMessageSecret()) != 32 {
			t.Fatal(err)
		}
		p.Options[1] = "one"
		if _, err = s.SendPoll(ctx, "session", p, "bad"); err != delivery.ErrInvalid {
			t.Fatal(err)
		}
	}
	if c.attempts != 4 {
		t.Fatal(c.attempts)
	}
}
