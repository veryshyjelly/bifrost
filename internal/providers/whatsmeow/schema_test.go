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
					t.Errorf("%s: missing hold: %v", f.Name(), err)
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
func TestHoldOnlyBeforeStorage(t *testing.T) {
	self := types.NewJID("12025550999", types.DefaultUserServer)
	peer := types.NewJID("12025550123", types.DefaultUserServer)
	r := Receiver{Self: self, Store: invalidTextStore{}, Session: "s", Fingerprint: [32]byte{1}}
	m := &waE2E.Message{Conversation: proto.String("")}
	e := &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: peer, Sender: peer}, ID: "id", Timestamp: time.Now()}, RawMessage: m, Message: m}
	if err := r.Admit(t.Context(), e); err != ErrUnsupportedContent {
		t.Fatal("parser did not hold", err)
	}
	m.Conversation = proto.String("text")
	if err := r.Admit(t.Context(), e); err != delivery.ErrInvalid {
		t.Fatal("storage failure hidden", err)
	}
}
