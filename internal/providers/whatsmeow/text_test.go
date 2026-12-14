package whatsmeow

import (
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"testing"
	"time"
)

func TestTextIdentityAndUnsupportedPayloads(t *testing.T) {
	self := types.NewADJID("12025550123", 0, 2)
	lid := types.NewJID("998877", types.HiddenUserServer)
	peer := types.NewJID("887766", types.HiddenUserServer)
	msg := events.Message{Info: types.MessageInfo{ID: "fixture", Timestamp: time.Now(), PushName: "12025550124", MessageSource: types.MessageSource{Chat: peer, Sender: peer}}, Message: &waE2E.Message{Conversation: proto.String("hello")}}
	n, err := Text(&msg, self, lid)
	if err != nil || n.SenderPhone != "" || n.Sender != "887766@lid" {
		t.Fatal(n, err)
	}
	msg.Info.SenderAlt = types.NewADJID("12025550124", 0, 1)
	n, err = Text(&msg, self, lid)
	if err != nil || n.SenderPhone != "12025550124" {
		t.Fatal(n, err)
	}
	for _, change := range []func(*events.Message){func(m *events.Message) { m.IsEdit = true }, func(m *events.Message) { m.IsViewOnce = true }, func(m *events.Message) { m.Info.IsFromMe = true }, func(m *events.Message) { m.Info.Chat = types.StatusBroadcastJID }, func(m *events.Message) { m.Message.ImageMessage = &waE2E.ImageMessage{} }, func(m *events.Message) { m.Info.Sender = lid }} {
		bad := msg
		bad.Message = proto.CloneOf(msg.Message)
		change(&bad)
		if _, err := Text(&bad, self, lid); err == nil {
			t.Fatal("unsupported source became ordinary text")
		}
	}
	msg.Info.IsFromMe = true
	msg.Info.Sender = lid
	n, err = Text(&msg, self, lid)
	if err != nil || n.Sender != n.Self || n.Name != "" || n.SenderPhone != "" {
		t.Fatal("unverified own echo", err)
	}
}
