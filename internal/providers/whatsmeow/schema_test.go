package whatsmeow

import (
	"context"
	"testing"
	"time"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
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

type invalidTextStore struct{ Admission }

func (invalidTextStore) AdmitNativeText(context.Context, [32]byte, string, identity.NativeText) (bool, error) {
	return false, delivery.ErrInvalid
}
func TestIgnoreOnlyBeforeStorage(t *testing.T) {
	self := types.NewJID("12025550999", types.DefaultUserServer)
	peer := types.NewJID("12025550123", types.DefaultUserServer)
	r := Receiver{Self: self, Store: invalidTextStore{}, Session: "s", Fingerprint: [32]byte{1}}
	m := &waE2E.Message{Conversation: proto.String("")}
	e := &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: peer, Sender: peer}, ID: "id", Timestamp: time.Now()}, RawMessage: m, Message: m}
	if err := r.Admit(t.Context(), e); err != ErrUnsupportedContent {
		t.Fatal("parser did not classify unsupported content", err)
	}
	m.Conversation = proto.String("text")
	if err := r.Admit(t.Context(), e); err != delivery.ErrInvalid {
		t.Fatal("storage failure hidden", err)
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
