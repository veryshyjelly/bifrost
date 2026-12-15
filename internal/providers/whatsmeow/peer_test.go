package whatsmeow

import (
	"errors"
	"testing"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestCanonicalNonceOnlyFromPrimary(t *testing.T) {
	r := Receiver{Store: &statusSink{}, Session: "session", Fingerprint: [32]byte{1}, Self: types.NewADJID("12025550123", 0, 2), LID: types.NewJID("12345000000001", types.HiddenUserServer)}
	fixture := func() *events.Message {
		result := &waE2E.PeerDataOperationRequestResponseMessage_PeerDataOperationResult{CompanionCanonicalUserNonceFetchRequestResponse: &waE2E.PeerDataOperationRequestResponseMessage_PeerDataOperationResult_CompanionCanonicalUserNonceFetchResponse{Nonce: proto.String("fixture"), WaFbid: proto.String("123"), ForceRefresh: proto.Bool(false)}}
		q := &waE2E.PeerDataOperationRequestResponseMessage{PeerDataOperationRequestType: waE2E.PeerDataOperationRequestType_COMPANION_CANONICAL_USER_NONCE_FETCH.Enum(), PeerDataOperationResult: []*waE2E.PeerDataOperationRequestResponseMessage_PeerDataOperationResult{result}}
		m := &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_PEER_DATA_OPERATION_REQUEST_RESPONSE_MESSAGE.Enum(), PeerDataOperationRequestResponseMessage: q}}
		return (&events.Message{RawMessage: m, Info: types.MessageInfo{ID: "control", Category: "peer", MessageSource: types.MessageSource{Sender: r.LID, Chat: r.LID, IsFromMe: true}}}).UnwrapRaw()
	}
	for range 2 {
		if err := r.Admit(t.Context(), fixture()); err != nil {
			t.Fatal(err)
		}
	}
	for name, change := range map[string]func(*events.Message){
		"foreign": func(e *events.Message) {
			e.Info.Sender = types.NewJID("12025550124", types.DefaultUserServer)
			e.Info.Chat = e.Info.Sender
		},
		"not-own":   func(e *events.Message) { e.Info.IsFromMe = false },
		"not-peer":  func(e *events.Message) { e.Info.Category = "" },
		"companion": func(e *events.Message) { e.Info.Sender = r.Self; e.Info.Chat = r.Self },
		"mixed":     func(e *events.Message) { e.Message.Conversation = proto.String("chat") },
		"wrapped":   func(e *events.Message) { e.RawMessage = &waE2E.Message{} },
		"unknown":   func(e *events.Message) { e.Message.ProtoReflect().SetUnknown([]byte{0xf8, 0x07, 1}) },
		"other": func(e *events.Message) {
			e.Message.ProtocolMessage.PeerDataOperationRequestResponseMessage.PeerDataOperationRequestType = waE2E.PeerDataOperationRequestType_PLACEHOLDER_MESSAGE_RESEND.Enum()
		},
		"empty": func(e *events.Message) {
			e.Message.ProtocolMessage.PeerDataOperationRequestResponseMessage.PeerDataOperationResult = nil
		},
		"extra": func(e *events.Message) {
			q := e.Message.ProtocolMessage.PeerDataOperationRequestResponseMessage
			q.PeerDataOperationResult = append(q.PeerDataOperationResult, q.PeerDataOperationResult[0])
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := fixture()
			change(e)
			if !errors.Is(r.Admit(t.Context(), e), delivery.ErrUnsupported) {
				t.Fatal("unexpected admission")
			}
		})
	}
}

func TestSecuritySettingOnlyFromPrimary(t *testing.T) {
	r := Receiver{Store: &statusSink{}, Session: "session", Fingerprint: [32]byte{1}, Self: types.NewADJID("12025550123", 0, 2), LID: types.NewJID("12345000000001", types.HiddenUserServer)}
	fixture := func(enabled bool) *events.Message {
		m := &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_INITIAL_SECURITY_NOTIFICATION_SETTING_SYNC.Enum(), InitialSecurityNotificationSettingSync: &waE2E.InitialSecurityNotificationSettingSync{SecurityNotificationEnabled: proto.Bool(enabled)}}}
		return (&events.Message{RawMessage: m, Info: types.MessageInfo{ID: "setting", Category: "peer", MessageSource: types.MessageSource{Sender: r.LID, Chat: r.LID, IsFromMe: true}}}).UnwrapRaw()
	}
	for _, enabled := range []bool{false, true} {
		if err := r.Admit(t.Context(), fixture(enabled)); err != nil {
			t.Fatal(err)
		}
	}
	for name, change := range map[string]func(*events.Message){
		"foreign": func(e *events.Message) {
			e.Info.Sender = types.NewJID("12025550124", types.DefaultUserServer)
			e.Info.Chat = e.Info.Sender
		},
		"not-peer": func(e *events.Message) { e.Info.Category = "" },
		"missing": func(e *events.Message) {
			e.Message.ProtocolMessage.InitialSecurityNotificationSettingSync.SecurityNotificationEnabled = nil
		},
		"unknown": func(e *events.Message) {
			e.Message.ProtocolMessage.InitialSecurityNotificationSettingSync.ProtoReflect().SetUnknown([]byte{0xf8, 0x07, 1})
		},
		"type":  func(e *events.Message) { e.Message.ProtocolMessage.Type = waE2E.ProtocolMessage_REVOKE.Enum() },
		"mixed": func(e *events.Message) { e.Message.Conversation = proto.String("chat") },
	} {
		t.Run(name, func(t *testing.T) {
			e := fixture(false)
			change(e)
			if !errors.Is(r.Admit(t.Context(), e), delivery.ErrUnsupported) {
				t.Fatal("unexpected admission")
			}
		})
	}
}
