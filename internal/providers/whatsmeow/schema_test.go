package whatsmeow

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestSDKMessageInventory(t *testing.T) {
	self := types.NewJID("12025550999", types.DefaultUserServer)
	peer := types.NewJID("12025550123", types.DefaultUserServer)
	receiver := Receiver{Self: self, Store: &statusSink{}, Session: "schema", Fingerprint: [32]byte{1}}
	fields := (&waE2E.Message{}).ProtoReflect().Descriptor().Fields()
	for i := 0; i < fields.Len(); i++ {
		f := fields.Get(i)
		role := messageFields[f.Name()]
		if role == roleUnclassified {
			t.Errorf("classify new SDK field %s", f.Name())
			continue
		}
		m := &waE2E.Message{}
		r := m.ProtoReflect()
		r.Set(f, r.NewField(f))
		if role == roleMetadata {
			if oneContent(m) {
				t.Fatal("roleMetadata counted as content")
			}
			continue
		}
		if role == roleUnsupported {
			for _, chat := range []types.JID{peer, types.NewJID("1234", types.GroupServer), types.StatusBroadcastJID} {
				e := (&events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: peer, IsGroup: chat != peer}, ID: "id", Timestamp: time.Now()}, RawMessage: m}).UnwrapRaw()
				if err := receiver.Admit(t.Context(), e); err != ErrUnsupportedContent {
					t.Errorf("%s: missing ignore classification: %v", f.Name(), err)
				}
			}
		}
		if got := payloadRole(m); got != role {
			t.Errorf("%s: got %d want %d", f.Name(), got, role)
		}
	}
	for name := range messageFields {
		if fields.ByName(name) == nil {
			t.Errorf("removed SDK field %s", name)
		}
	}
}

type invalidTextStore struct {
	Admission
	failure error
}

func (s invalidTextStore) AdmitNativeText(context.Context, [32]byte, string, identity.NativeText) (bool, error) {
	return false, s.failure
}
func TestIgnoreOnlyBeforeStorage(t *testing.T) {
	self := types.NewJID("12025550999", types.DefaultUserServer)
	peer := types.NewJID("12025550123", types.DefaultUserServer)
	r := Receiver{Self: self, Store: invalidTextStore{failure: delivery.ErrInvalid}, Session: "s", Fingerprint: [32]byte{1}}
	m := &waE2E.Message{Conversation: proto.String("")}
	e := &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: peer, Sender: peer}, ID: "id", Timestamp: time.Now()}, RawMessage: m, Message: m}
	if err := r.Admit(t.Context(), e); err != ErrUnsupportedContent {
		t.Fatal("parser did not classify unsupported content", err)
	}
	m.Conversation = proto.String("text")
	if err := r.Admit(t.Context(), e); err != delivery.ErrInvalid {
		t.Fatal("storage failure hidden", err)
	}
	for _, failure := range []error{ErrUnsupportedContent, &inputRejection{delivery.ErrUnsupported}} {
		r.Store = invalidTextStore{failure: failure}
		err := r.Admit(t.Context(), e)
		if !errors.Is(err, failure) || IsInputRejection(err) || err == ErrUnsupportedContent {
			t.Fatal("execution returned parser disposition", err)
		}
	}
}

func TestEncryptedApplicationIgnore(t *testing.T) {
	self := types.NewJID("12025550999", types.DefaultUserServer)
	peer := types.NewJID("12025550123", types.DefaultUserServer)
	r := Receiver{Self: self, Store: &statusSink{}, Session: "schema", Fingerprint: [32]byte{1}}
	secret := &waE2E.SecretEncryptedMessage{}
	m := &waE2E.Message{MessageContextInfo: &waE2E.MessageContextInfo{}, SecretEncryptedMessage: secret}
	e := (&events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: types.NewJID("1234", types.GroupServer), Sender: peer, IsGroup: true}, ID: "id", Timestamp: time.Now()}, RawMessage: m}).UnwrapRaw()
	check := func(ignore bool) {
		t.Helper()
		err := r.Admit(t.Context(), e)
		if err == nil || (err == ErrUnsupportedContent) != ignore || (Preview(t.Context(), e, self, types.EmptyJID) == "ignore") != ignore {
			t.Fatalf("type %v: expected ignore=%t, got %v", secret.GetSecretEncType(), ignore, err)
		}
	}
	check(false)
	for _, kind := range []waE2E.SecretEncryptedMessage_SecretEncType{0, 999, 1, 2, 3, 4, 5} {
		secret.SecretEncType = kind.Enum()
		check(kind >= 1 && kind <= 5)
	}
	e.Info.Edit = types.EditAttributeMessageEdit
	check(false)
	secret.SecretEncType = waE2E.SecretEncryptedMessage_MESSAGE_EDIT.Enum()
	check(true)
	if e.Info.Edit != types.EditAttributeMessageEdit {
		t.Fatal("original changed")
	}
	e.Info.Edit = types.EditAttributeSenderRevoke
	check(false)
	e.Info.Edit = ""
	e.Info.Category = "peer"
	check(false)
	e.Info.Category = ""
	m.Conversation = proto.String("mixed")
	check(false)
	m.Conversation = nil
	secret.ProtoReflect().SetUnknown([]byte{0x78, 1})
	check(false)
	secret.ProtoReflect().SetUnknown(nil)
	e.Info.Sender = types.EmptyJID
	check(false)
}

func TestOwnStatusEcho(t *testing.T) {
	self := types.NewJID("12025550999", types.DefaultUserServer)
	child := &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{}, MessageContextInfo: &waE2E.MessageContextInfo{}}
	raw := &waE2E.Message{DeviceSentMessage: &waE2E.DeviceSentMessage{DestinationJID: proto.String(types.StatusBroadcastJID.String()), Message: child}, MessageContextInfo: &waE2E.MessageContextInfo{}}
	info := types.MessageInfo{MessageSource: types.MessageSource{Chat: types.StatusBroadcastJID, Sender: self, IsGroup: true, IsFromMe: true}, ID: "echo", Timestamp: time.Now()}
	check := func(want string) {
		t.Helper()
		e := (&events.Message{Info: info, RawMessage: raw}).UnwrapRaw()
		if got := Preview(t.Context(), e, self, types.EmptyJID); got != want {
			t.Fatal(got, want)
		}
	}
	check("ignore")
	info.Category = "peer"
	check("validation-failed")
	info.Category = ""
	info.Sender = types.NewJID("12025550123", types.DefaultUserServer)
	check("identity-conflict")
	info.Sender = self
	child.Conversation = proto.String("mixed")
	check("validation-failed")
	child.Conversation = nil
	raw.DeviceSentMessage.DestinationJID = proto.String(self.String())
	check("validation-failed")
}

func TestApplicationFilter(t *testing.T) {
	self := types.NewJID("12025550999", types.DefaultUserServer)
	peer := types.NewJID("12025550123", types.DefaultUserServer)
	info := types.MessageInfo{MessageSource: types.MessageSource{Chat: peer, Sender: peer}, ID: "wrapped", Timestamp: time.Now()}
	raw := &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{TemplateMessage: &waE2E.TemplateMessage{}}}}
	check := func(want string) {
		t.Helper()
		e := (&events.Message{Info: info, RawMessage: raw}).UnwrapRaw()
		if got := Preview(t.Context(), e, self, types.EmptyJID); got != want {
			t.Fatal(got, want)
		}
	}
	check("ignore")
	raw.Conversation = proto.String("mixed")
	check("validation-failed")
	raw.Conversation = nil
	raw.EphemeralMessage.Message = &waE2E.Message{Conversation: proto.String("valid")}
	check("validated")
	info.Chat = types.StatusBroadcastJID
	info.IsGroup = true
	check("validated")
	raw = &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{}}
	check("ignore")
}
func TestPassiveStatusMutation(t *testing.T) {
	self := types.NewJID("12025550999", types.DefaultUserServer)
	p := &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: &waCommon.MessageKey{ID: proto.String("post")}, TimestampMS: proto.Int64(123), EditedMessage: &waE2E.Message{Conversation: proto.String("edited")}}
	m := &waE2E.Message{ProtocolMessage: p, MessageContextInfo: &waE2E.MessageContextInfo{}}
	e := &events.Message{Message: m, RawMessage: m, Info: types.MessageInfo{ID: "action", Timestamp: time.Now(), Edit: types.EditAttributeMessageEdit, MessageSource: types.MessageSource{Sender: types.NewJID("12025550123", types.DefaultUserServer), Chat: types.StatusBroadcastJID, IsGroup: true}}}
	check := func(ignore bool) {
		t.Helper()
		got := Preview(t.Context(), e, self, types.EmptyJID)
		if (got == "ignore") != ignore {
			t.Fatal(got)
		}
	}
	check(true)
	e.Info.Category = "peer"
	check(false)
	e.Info.Category = ""
	p.HistorySyncNotification = &waE2E.HistorySyncNotification{}
	check(false)
	p.HistorySyncNotification = nil
	p.Type = waE2E.ProtocolMessage_REVOKE.Enum()
	p.EditedMessage = nil
	check(false)
	e.Info.Edit = types.EditAttributeSenderRevoke
	check(true)
	e.Info.Sender = self
	check(false)
}

type rejectingActionStore struct{ Admission }

func (rejectingActionStore) AdmitNativeUpdate(context.Context, [32]byte, string, identity.NativeUpdate) (bool, error) {
	return false, delivery.ErrUnsupported
}

func TestUnsupportedApplicationAction(t *testing.T) {
	self := types.NewJID("12025550999", types.DefaultUserServer)
	peer := types.NewJID("12025550123", types.DefaultUserServer)
	group := types.NewJID("1234", types.GroupServer)
	info := types.MessageInfo{ID: "action", Timestamp: time.Now(), Edit: types.EditAttributeMessageEdit, MessageSource: types.MessageSource{Sender: peer, Chat: group, IsGroup: true}}
	reaction := &waE2E.ReactionMessage{Text: proto.String("👍"), Key: &waCommon.MessageKey{ID: proto.String("post"), FromMe: proto.Bool(true), RemoteJID: proto.String(group.String())}}
	m := &waE2E.Message{ReactionMessage: reaction}
	e := &events.Message{Info: info, Message: m, RawMessage: m}
	check := func(want string) {
		t.Helper()
		if got := Preview(t.Context(), e, self, types.EmptyJID); got != want {
			t.Fatalf("got %s want %s", got, want)
		}
	}
	check("ignore")
	if e.Info.Edit != info.Edit {
		t.Fatal("mutated source")
	}
	e.Info.Category = "peer"
	check("validation-failed")
	e.Info.Category = ""
	e.Info.Sender = self
	check("identity-conflict")
	e.Info.Sender = peer
	m.Conversation = proto.String("mixed")
	check("validation-failed")
	m.Conversation = nil
	e.Info.Edit = ""
	check("validated")
	r := Receiver{Store: rejectingActionStore{}, Self: self, Session: "fixture", Fingerprint: [32]byte{1}}
	if err := r.Admit(t.Context(), e); err != delivery.ErrUnsupported {
		t.Fatal("storage rejection hidden", err)
	}
	reaction.Text = proto.String("")
	e.Info.Edit = types.EditAttributeSenderRevoke
	check("validated")
}

func TestIncompleteVoteStopsOnlyOrderedAdmission(t *testing.T) {
	peer := types.NewJID("12025550123", types.DefaultUserServer)
	r := Receiver{Self: types.NewJID("12025550999", types.DefaultUserServer), Store: &statusSink{}, Session: "fixture", Fingerprint: [32]byte{1}}
	m := &waE2E.Message{PollUpdateMessage: &waE2E.PollUpdateMessage{}}
	e := &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: peer, Sender: peer}, ID: "vote", Timestamp: time.Now()}, RawMessage: m, Message: m}
	if err := r.Admit(t.Context(), e); !IsInputRejection(err) || !errors.Is(err, delivery.ErrIncomplete) || Preview(t.Context(), e, r.Self, r.LID) != "validation-failed" {
		t.Fatal(err)
	}
}

func TestOwnGroupUnschedule(t *testing.T) {
	self := types.NewJID("12025550999", types.DefaultUserServer)
	group := types.NewJID("12345", types.GroupServer)
	p := &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_MESSAGE_UNSCHEDULE.Enum(), Key: &waCommon.MessageKey{ID: proto.String("scheduled")}}
	m := &waE2E.Message{ProtocolMessage: p}
	e := &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: group, Sender: self, IsGroup: true, IsFromMe: true}, ID: "cancel", Timestamp: time.Now(), Edit: types.EditAttributeMessageEdit}, Message: m, RawMessage: m}
	preview := func() string { return Preview(t.Context(), e, self, types.EmptyJID) }
	if preview() != "ignore" || e.Info.Edit == "" {
		t.Fatal("own cancellation not isolated")
	}
	e.Info.Sender = types.NewJID("12025550123", types.DefaultUserServer)
	if preview() == "ignore" {
		t.Fatal("foreign sender")
	}
	e.Info.Sender = self
	m.Conversation = proto.String("content")
	if preview() == "ignore" {
		t.Fatal("mixed content")
	}
	m.Conversation = nil
	p.Key = nil
	if preview() == "ignore" {
		t.Fatal("missing target")
	}
}
