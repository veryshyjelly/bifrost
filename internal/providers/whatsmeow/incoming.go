package whatsmeow

import (
	"cmp"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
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

// Ignoring content is only safe for an unambiguous chat child, never for a protocol
// wrapper or an unverified participant. Source identity is checked first.
func unsupportedChat(e *events.Message) error {
	m := e.Message
	if e.RawMessage == m && e.Info.Category != "peer" && ignorablePayload(m) {
		return ErrUnsupportedContent
	}
	return delivery.ErrUnsupported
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
	p := cmp.Or(m.PollCreationMessage, m.PollCreationMessageV2, m.PollCreationMessageV3, m.PollCreationMessageV5, m.PollCreationMessageV6)
	switch {
	case m.LocationMessage != nil:
		l := m.LocationMessage
		if l.GetIsLive() {
			return zero, unsupportedChat(e)
		}
		if l.DegreesLatitude == nil || l.DegreesLongitude == nil {
			return zero, delivery.ErrUnsupported
		}
		n.Kind = sdk.MsgLocation
		n.Location = &sdk.MessageLocation{Latitude: l.GetDegreesLatitude(), Longitude: l.GetDegreesLongitude(), Description: l.GetName(), Address: l.GetAddress(), URL: l.GetURL()}
		ci = l.ContextInfo
	case m.ContactMessage != nil:
		n.Kind = sdk.MsgContact
		n.Body = m.ContactMessage.GetVcard()
		ci = m.ContactMessage.ContextInfo
	case p != nil:
		content := p.GetPollContentType()
		if p.GetPollType() != waE2E.PollType_POLL || p.CorrectAnswer != nil || p.GetAllowAddOption() ||
			p.GetHideParticipantName() || p.GetEndTime() != 0 || len(p.ProtoReflect().GetUnknown()) != 0 ||
			(content != waE2E.PollContentType_TEXT && content != waE2E.PollContentType_UNKNOWN_POLL_CONTENT_TYPE) {
			return zero, unsupportedChat(e)
		}
		count := p.GetSelectableOptionsCount()
		if count > 1 && int(count) != len(p.GetOptions()) {
			return zero, unsupportedChat(e)
		}
		n.Kind = sdk.MsgPoll
		n.Poll = &sdk.ChatHistoryPoll{Name: p.GetName(), AllowMultipleAnswers: count != 1}
		ci = p.ContextInfo
		for _, o := range p.GetOptions() {
			n.Poll.Options = append(n.Poll.Options, o.GetOptionName())
		}
	default:
		return zero, unsupportedChat(e)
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

// CompletedGroupContent separates one application payload from its SDK setup
// only after the SDK marker has cleared. It never recovers protocol state.
func CompletedGroupContent(env wm.EventBufferEnvelope, raw *waE2E.Message) *waE2E.Message {
	if env.Version != 2 || env.Info.ID == "" || env.Info.Category == "peer" || raw.GetSenderKeyDistributionMessage() == nil || raw.ProtocolMessage != nil {
		return nil
	}
	setup := &waE2E.Message{SenderKeyDistributionMessage: raw.SenderKeyDistributionMessage}
	if !wm.IsBufferedDistribution(env, setup) {
		return nil
	}
	content := proto.CloneOf(raw)
	content.SenderKeyDistributionMessage = nil
	if role := payloadRole(content); role != roleApplication && role != roleMutation && role != roleUnsupported && role != roleWrapper {
		return nil
	}
	return content
}
