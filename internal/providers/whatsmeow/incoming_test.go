package whatsmeow

import (
	"testing"
	"time"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestStructuredSourceGuards(t *testing.T) {
	self := types.NewJID("12025550999", types.DefaultUserServer)
	peer := types.NewJID("12025550123", types.DefaultUserServer)
	poll := (&wm.Client{}).BuildPollCreation("Pick", []string{"red", "blue"}, 0).PollCreationMessage
	e := &events.Message{Info: types.MessageInfo{ID: "poll", Timestamp: time.Now(), MessageSource: types.MessageSource{Chat: peer, Sender: peer}}}
	for _, m := range []*waE2E.Message{{PollCreationMessage: poll}, {PollCreationMessageV2: poll}, {PollCreationMessageV3: poll}} {
		e.Message = m
		n, err := Structured(e, self, types.EmptyJID)
		if err != nil || !n.Poll.AllowMultipleAnswers || n.Poll.Options[1] != "blue" {
			t.Fatal(err)
		}
		if _, err = Text(e, self, types.EmptyJID); err == nil {
			t.Fatal("poll admitted as text")
		}
		e.IsViewOnce = true
		if _, err = Structured(e, self, types.EmptyJID); err == nil {
			t.Fatal("view once accepted")
		}
		e.IsViewOnce = false
		m.Conversation = proto.String("other")
		if _, err = Structured(e, self, types.EmptyJID); err == nil {
			t.Fatal("mixed payload accepted")
		}
	}
}

func TestRemovedReactionIsNotRevoke(t *testing.T) {
	self := types.NewJID("12025550999", types.DefaultUserServer)
	peer := types.NewJID("12025550123", types.DefaultUserServer)
	info := types.MessageInfo{ID: "delta", Timestamp: time.Now(), MessageSource: types.MessageSource{Chat: peer, Sender: peer}, Edit: types.EditAttributeSenderRevoke}
	e := &events.Message{Info: info, Message: (&wm.Client{}).BuildReaction(self, self, "original", "")}
	u, err := Update(e, self, types.EmptyJID)
	if err != nil || u.Event != sdk.EventMessageReaction || u.Author != "12025550999@c.us" || u.Body != "" {
		t.Fatal(u, err)
	}
	e.Message.ReactionMessage.Key.RemoteJID = proto.String("12025550122@s.whatsapp.net")
	if _, err = Update(e, self, types.EmptyJID); err == nil {
		t.Fatal("cross-chat action")
	}
}
