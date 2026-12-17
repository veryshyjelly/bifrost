package whatsmeow

import (
	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// oneContent rejects ambiguous payloads, including unrecognized future fields.
func oneContent(m *waE2E.Message) bool {
	if m == nil || len(m.ProtoReflect().GetUnknown()) != 0 {
		return false
	}
	n := 0
	m.ProtoReflect().Range(func(f protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if f.Name() != "messageContextInfo" {
			n++
		}
		return n <= 1
	})
	return n == 1
}
func Structured(e *events.Message, self, lid types.JID) (identity.NativeStructured, error) {
	var zero identity.NativeStructured
	src, err := sourceIdentity(e, self, lid)
	if err != nil {
		return zero, err
	}
	m := e.Message
	if !oneContent(m) {
		return zero, delivery.ErrUnsupported
	}
	n := identity.NativeStructured{NativeText: src}
	var ci *waE2E.ContextInfo
	switch {
	case m.LocationMessage != nil:
		l := m.LocationMessage
		if l.DegreesLatitude == nil || l.DegreesLongitude == nil || l.GetIsLive() {
			return zero, delivery.ErrUnsupported
		}
		n.Kind = sdk.MsgLocation
		n.Location = &sdk.MessageLocation{Latitude: l.GetDegreesLatitude(), Longitude: l.GetDegreesLongitude(), Description: l.GetName(), Address: l.GetAddress(), URL: l.GetURL()}
		ci = l.ContextInfo
	case m.ContactMessage != nil:
		n.Kind = sdk.MsgContact
		n.Body = m.ContactMessage.GetVcard()
		ci = m.ContactMessage.ContextInfo
	case m.PollCreationMessage != nil || m.PollCreationMessageV2 != nil || m.PollCreationMessageV3 != nil:
		p := m.PollCreationMessage
		if p == nil {
			p = m.PollCreationMessageV2
		}
		if p == nil {
			p = m.PollCreationMessageV3
		}
		count := p.GetSelectableOptionsCount()
		if count > 1 && int(count) != len(p.GetOptions()) {
			return zero, delivery.ErrUnsupported
		}
		n.Kind = sdk.MsgPoll
		n.Poll = &sdk.ChatHistoryPoll{Name: p.GetName(), AllowMultipleAnswers: count != 1}
		ci = p.ContextInfo
		for _, o := range p.GetOptions() {
			n.Poll.Options = append(n.Poll.Options, o.GetOptionName())
		}
	default:
		if e.RawMessage == m && e.Info.Category != "peer" && m.ProtocolMessage == nil && m.SenderKeyDistributionMessage == nil {
			return zero, ErrUnsupportedContent
		}
		return zero, delivery.ErrUnsupported
	}
	if !n.Valid() {
		return zero, delivery.ErrInvalid
	}
	if err = applyContext(&n.NativeText, ci, e.Info.Chat, lid); err != nil {
		return zero, err
	}
	return n, nil
}

// TextStatus is passive: it never requests a receipt or treats the broadcast
// as a normal conversation. Media and own-device posts need separate evidence.
func TextStatus(e *events.Message, self, lid types.JID) (identity.NativeUpdate, error) {
	if e == nil || e.Info.Chat != types.StatusBroadcastJID || e.Info.IsFromMe || e.Info.Sender.IsEmpty() {
		return identity.NativeUpdate{}, delivery.ErrUnsupported
	}
	copy := *e
	// Authenticate the author as a person, not the broadcast JID.
	copy.Info.Chat = e.Info.Sender.ToNonAD()
	copy.Info.IsGroup = false
	n, err := Text(&copy, self, lid)
	if err != nil {
		return identity.NativeUpdate{}, err
	}
	n.Chat = types.StatusBroadcastJID.String()
	return identity.NativeUpdate{NativeText: n, Event: sdk.EventStatusReceived}, nil
}
