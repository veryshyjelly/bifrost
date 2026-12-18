package whatsmeow

import (
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
	"testing"
)

func TestCompletedGroupContent(t *testing.T) {
	group := types.NewJID("12345", types.GroupServer)
	env := wm.EventBufferEnvelope{Version: 2, Type: "msg", Info: types.MessageInfo{ID: "media", MessageSource: types.MessageSource{IsGroup: true, Chat: group, Sender: types.NewJID("222", types.HiddenUserServer)}}}
	m := &waE2E.Message{SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{GroupID: proto.String(group.String()), AxolotlSenderKeyDistributionMessage: []byte{1}}, ImageMessage: &waE2E.ImageMessage{Caption: proto.String("caption")}}
	got := CompletedGroupContent(env, m)
	if got == nil || got.SenderKeyDistributionMessage != nil || m.SenderKeyDistributionMessage == nil || !proto.Equal(got.ImageMessage, m.ImageMessage) {
		t.Fatal("media projection")
	}
	reject := func() {
		t.Helper()
		if CompletedGroupContent(env, m) != nil {
			t.Fatal("unsafe projection")
		}
	}
	env.Type = "skmsg"
	reject()
	env.Type = "msg"
	m.Conversation = proto.String("mixed")
	reject()
	m.Conversation = nil
	m.ImageMessage = nil
	reject()
	m.ProtocolMessage = &waE2E.ProtocolMessage{}
	reject()
	m.ProtocolMessage = nil
	m.ReactionMessage = &waE2E.ReactionMessage{}
	m.SenderKeyDistributionMessage.GroupID = proto.String("other@g.us")
	reject()
}
