package whatsmeow

import (
	"bytes"
	"context"
	"errors"
	"testing"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/providers"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type actionClient struct {
	packetClient
	interactionClient
	target identity.NativeInteraction
}

func (c *actionClient) NativeInteraction(_ context.Context, _, chat, id string) (identity.NativeInteraction, error) {
	if chat != packetChat || id != "retained" {
		return identity.NativeInteraction{}, delivery.ErrIncomplete
	}
	return c.target, nil
}

type voteSecrets struct {
	store.MsgSecretStore
	key []byte
}

func (v *voteSecrets) GetMessageSecret(_ context.Context, chat, author types.JID, id string) ([]byte, types.JID, error) {
	if chat != author || id != "original" {
		return nil, types.EmptyJID, delivery.ErrInvalid
	}
	return v.key, author, nil
}
func TestNativeInteractions(t *testing.T) {
	ctx := t.Context()
	self := types.NewJID("12025550999", types.DefaultUserServer)
	real := &wm.Client{Store: &store.Device{ID: &self}}
	c := &actionClient{interactionClient: real, target: identity.NativeInteraction{Stanza: "original", Sender: packetChat}}
	s, err := NewSender(ctx, "session", func() error { return nil }, c, c)
	if err != nil {
		t.Fatal(err)
	}
	edit := sdk.EditMessageRequest{ChatID: packetChat, MessageID: "retained", Body: "replacement", Mentions: []string{packetChat}}
	if _, err = s.Edit(ctx, "session", edit); err != delivery.ErrUnsupported {
		t.Fatal(err)
	}
	everyone := true
	del := sdk.DeleteMessageRequest{ChatID: packetChat, MessageID: "retained", ForEveryone: &everyone}
	if err = s.DeleteMessage(ctx, "session", del); err != delivery.ErrUnsupported {
		t.Fatal(err)
	}
	react := sdk.ReactMessageRequest{ChatID: packetChat, MessageID: "retained", Emoji: "😀"}
	if err = s.React(ctx, "session", react); err != nil || c.packet.GetReactionMessage().GetKey().GetID() != "original" || c.packet.GetReactionMessage().GetKey().GetFromMe() {
		t.Fatal(err)
	}
	react.Emoji = ""
	if err = s.React(ctx, "session", react); err != nil || c.packet.GetReactionMessage().GetText() != "" {
		t.Fatal(err)
	}
	c.target.Sender = "12025550999@lid"
	if err = s.React(ctx, "session", react); !errors.Is(err, identity.ErrConflict) || !errors.Is(err, delivery.ErrInvalid) {
		t.Fatal(err)
	}
	c.target.Sender = "12025550999@c.us"
	c.target.Own = true
	r, err := s.Edit(ctx, "session", edit)
	if err != nil || r.MessageID != "retained" {
		t.Fatal(err)
	}
	protoEdit := c.packet.GetEditedMessage().GetMessage().GetProtocolMessage()
	if protoEdit.GetKey().GetID() != "original" || len(protoEdit.GetEditedMessage().GetExtendedTextMessage().GetContextInfo().GetMentionedJID()) != 1 {
		t.Fatal("incorrect edit")
	}
	if err = s.DeleteMessage(ctx, "session", del); err != nil || !c.packet.GetProtocolMessage().GetKey().GetFromMe() {
		t.Fatal(err)
	}
	everyone = false
	if err = s.DeleteMessage(ctx, "session", del); err != delivery.ErrInvalid {
		t.Fatal(err)
	}
	if c.attempts != 4 {
		t.Fatal(c.attempts)
	}
}
func TestNativeVoteRoundTrip(t *testing.T) {
	ctx := t.Context()
	self := types.NewJID("12025550999", types.DefaultUserServer)
	keys := &voteSecrets{}
	real := &wm.Client{Store: &store.Device{ID: &self, MsgSecrets: keys}}
	c := &actionClient{interactionClient: real, target: identity.NativeInteraction{Stanza: "original", Sender: packetChat}}
	s, err := NewSender(ctx, "session", func() error { return nil }, c, c)
	if err != nil {
		t.Fatal(err)
	}
	vote := sdk.VotePollRequest{ChatID: packetChat, PollMessageID: "retained"}
	var refusal *providers.Error
	if err = s.VotePoll(ctx, "session", vote); !errors.As(err, &refusal) || refusal.Status != 404 || c.attempts != 0 {
		t.Fatal(err)
	}
	keys.key = bytes.Repeat([]byte{5}, 32)
	chat, _ := destination(packetChat, false)
	for _, options := range [][]string{{"A", "B"}, {"B"}, nil} {
		vote.Options = options
		if err = s.VotePoll(ctx, "session", vote); err != nil {
			t.Fatal(err)
		}
		evt := &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: self, IsFromMe: true}}, Message: c.packet}
		got, err := real.DecryptPollVote(ctx, evt)
		if err != nil || len(got.GetSelectedOptions()) != len(options) {
			t.Fatal(err)
		}
		for i, h := range wm.HashPollOptions(options) {
			if !bytes.Equal(h, got.SelectedOptions[i]) {
				t.Fatal("vote changed")
			}
		}
	}
	c.result = "lost"
	if err = s.VotePoll(ctx, "session", vote); !errors.As(err, &refusal) || !refusal.Retry || refusal.Uncertain {
		t.Fatal(err)
	}
	if err = s.VotePoll(ctx, "session", vote); err != delivery.ErrLocalRetry || c.attempts != 4 {
		t.Fatal(err, c.attempts)
	}
}

func TestNativeCaptionEditUsesOriginalKindAndExplicitEmptyCaption(t *testing.T) {
	ctx := t.Context()
	self := types.NewJID("12025550999", types.DefaultUserServer)
	c := &actionClient{interactionClient: &wm.Client{Store: &store.Device{ID: &self}}, target: identity.NativeInteraction{Stanza: "original", Sender: "12025550999@c.us", Own: true}}
	s, err := NewSender(ctx, "session", func() error { return nil }, c, c)
	if err != nil {
		t.Fatal(err)
	}
	p := sdk.EditMessageRequest{ChatID: packetChat, MessageID: "retained"}
	for _, kind := range []string{"photo", "video", "document"} {
		c.target.Kind = kind
		for _, p.Body = range []string{"updated", ""} {
			r, err := s.Edit(ctx, "session", p)
			if err != nil || r.MessageID != "retained" {
				t.Fatal(kind, err)
			}
			e := c.packet.GetEditedMessage().GetMessage().GetProtocolMessage()
			m := e.GetEditedMessage()
			if m == nil || m.ExtendedTextMessage != nil || e.GetKey().GetID() != "original" || !e.GetKey().GetFromMe() {
				t.Fatal("not a caption edit")
			}
			var caption *string
			switch kind {
			case "photo":
				caption = m.ImageMessage.Caption
			case "video":
				caption = m.VideoMessage.Caption
			case "document":
				caption = m.DocumentMessage.Caption
			}
			if caption == nil || *caption != p.Body {
				t.Fatal(kind, "missing or changed caption")
			}
		}
	}
	for _, kind := range []string{"", "sticker", "voice", "poll"} {
		c.target.Kind = kind
		if _, err := s.Edit(ctx, "session", p); err != delivery.ErrUnsupported {
			t.Fatal(kind, err)
		}
	}
	if c.attempts != 6 {
		t.Fatal(c.attempts)
	}
	c.target.Kind = "photo"
	c.result = "lost"
	if _, err := s.Edit(ctx, "session", p); err != delivery.ErrUncertain {
		t.Fatal(err)
	}
	if _, err := s.Edit(ctx, "session", p); err != delivery.ErrLocalRetry || c.attempts != 7 {
		t.Fatal(err, c.attempts)
	}
}
