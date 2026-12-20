package whatsmeow

import (
	"context"
	"fmt"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type Admission interface {
	AdmitNativeMedia(context.Context, [32]byte, string, identity.NativeText, identity.NativeMedia) (bool, error)
	AdmitNativeText(context.Context, [32]byte, string, identity.NativeText) (bool, error)
	AdmitNativeStructured(context.Context, [32]byte, string, identity.NativeStructured) (bool, error)
	AdmitNativeUpdate(context.Context, [32]byte, string, identity.NativeUpdate) (bool, error)
}

// ErrUnsupportedContent is returned only before any storage attempt for an
// authenticated, unambiguous chat payload without a supported representation.
var ErrUnsupportedContent = fmt.Errorf("unsupported chat content: %w", delivery.ErrUnsupported)

// Receiver belongs to one authenticated generation. Pass its Admit method to
// Inbox.Handoff. Only a pre-storage classification may retire unsupported content.
type Receiver struct {
	Store       Admission
	Session     string
	Fingerprint [32]byte
	Self, LID   types.JID
	Votes       VoteDecryptor
	media       *MediaSource
}

func (r Receiver) Admit(ctx context.Context, e *events.Message) error {
	if r.Store == nil || r.Session == "" || r.Fingerprint == [32]byte{} || e == nil || e.Message == nil {
		return delivery.ErrInvalid
	}
	return r.route(ctx, e, false)
}

func (r Receiver) route(ctx context.Context, e *events.Message, preview bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m := e.Message
	// Route only the supported application subset. Never classify a storage
	// result, peer packet or SDK control as irrelevant chat content.
	role := payloadRole(m)
	status := e.Info.Chat == types.StatusBroadcastJID
	if status && statusMutation(e) {
		source := *e
		source.Info.Edit = ""
		return r.ignoreApplication(&source, delivery.ErrUnsupported)
	}
	if role == roleUnsupported || (status && (e.Info.IsFromMe || role == roleMutation) && (ignorablePayload(m) || role == roleMutation)) {
		return r.ignoreApplication(e, delivery.ErrUnsupported)
	}
	if m.ImageMessage.GetViewOnce() || m.VideoMessage.GetViewOnce() || m.AudioMessage.GetViewOnce() || e.IsViewOnce {
		return r.ignorePrivateMedia(e)
	}
	var u identity.NativeUpdate
	var err error
	switch {
	case m.ProtocolMessage.GetMemberLabel() != nil || m.ProtocolMessage.GetType() == waE2E.ProtocolMessage_GROUP_MEMBER_LABEL_CHANGE:
		return r.groupMemberLabel(e)
	case m.ProtocolMessage.GetPeerDataOperationRequestResponseMessage() != nil, m.ProtocolMessage.GetInitialSecurityNotificationSettingSync() != nil:
		// Handoff commits only the authenticated inbox marker.
		if r.primaryMetadata(e) {
			return nil
		}
		return delivery.ErrUnsupported
	case m.ProtocolMessage.GetHistorySyncNotification() != nil:
		if preview {
			return errRequiresSDK
		}
		return r.statusPage(ctx, e)
	case m.ImageMessage != nil || m.VideoMessage != nil || m.AudioMessage != nil || m.DocumentMessage != nil || m.StickerMessage != nil:
		n, media, err := incomingMedia(e, r.Self, r.LID)
		if err != nil {
			return r.payloadError(e, err)
		}
		if preview {
			return nil
		}
		_, err = r.Store.AdmitNativeMedia(ctx, r.Fingerprint, r.Session, n, media)
		return err
	case e.Info.Chat == types.StatusBroadcastJID:
		u, err = TextStatus(e, r.Self, r.LID)
	case m.PollUpdateMessage != nil:
		if preview {
			return errRequiresSDK
		}
		u, err = IncomingVote(ctx, r.Votes, e, r.Self, r.LID)
	case m.ProtocolMessage != nil || m.ReactionMessage != nil:
		u, err = Update(e, r.Self, r.LID)
	case m.Conversation != nil || m.ExtendedTextMessage != nil:
		n, err := Text(e, r.Self, r.LID)
		if err != nil {
			return r.payloadError(e, err)
		}
		if preview {
			return nil
		}
		_, err = r.Store.AdmitNativeText(ctx, r.Fingerprint, r.Session, n)
		return err
	default:
		n, err := Structured(e, r.Self, r.LID)
		if err != nil {
			return r.payloadError(e, err)
		}
		if preview {
			return nil
		}
		_, err = r.Store.AdmitNativeStructured(ctx, r.Fingerprint, r.Session, n)
		return err
	}
	if err != nil {
		return r.payloadError(e, err)
	}
	if preview {
		return nil
	}
	_, err = r.Store.AdmitNativeUpdate(ctx, r.Fingerprint, r.Session, u)
	return err
}

// Validate identity without ever admitting a private payload. Accept only an
// exact SDK-unwrapped view-once child, not arbitrary nested wrappers.
func (r Receiver) ignorePrivateMedia(e *events.Message) error {
	m, raw := e.Message, e.RawMessage
	if !oneContent(m) || !oneContent(raw) || e.Info.Category == "peer" || (m.ImageMessage == nil && m.VideoMessage == nil && m.AudioMessage == nil) {
		return delivery.ErrUnsupported
	}
	if e.IsViewOnce {
		var wrapper *waE2E.FutureProofMessage
		switch {
		case e.IsViewOnceV2Extension:
			wrapper = raw.ViewOnceMessageV2Extension
		case e.IsViewOnceV2:
			wrapper = raw.ViewOnceMessageV2
		default:
			wrapper = raw.ViewOnceMessage
		}
		if wrapper.GetMessage() != m || len(wrapper.ProtoReflect().GetUnknown()) != 0 {
			return delivery.ErrUnsupported
		}
	} else if raw != m {
		return delivery.ErrUnsupported
	}
	source := *e
	source.IsViewOnce, source.IsViewOnceV2, source.IsViewOnceV2Extension = false, false, false
	return r.ignoreSource(source)
}

// Multicast is not relayable. Clear only on a validation copy, never on a
// packet that can reach admission. All sender and chat checks still apply.
func (r Receiver) ignoreSource(source events.Message) error {
	source.Info.Multicast = false
	if _, err := sourceIdentity(&source, r.Self, r.LID); err != nil {
		return err
	}
	return ErrUnsupportedContent
}

// payloadError is deliberately called only on parser failures, never on an
// admission result. Storage can return the same errors for very different reasons.
func (r Receiver) payloadError(e *events.Message, err error) error {
	if err != delivery.ErrInvalid && err != delivery.ErrUnsupported {
		return err
	}
	if !ignorablePayload(e.Message) && payloadRole(e.Message) != roleMutation {
		return err
	}
	return r.ignoreApplication(e, err)
}

func (r Receiver) ignoreApplication(e *events.Message, err error) error {
	if e.Info.Category == "peer" || !applicationEnvelope(e) {
		return err
	}
	source := *e
	// The action attribute affects relay semantics, not who sent the
	// envelope. Never modify the packet seen by parsers or storage.
	switch payloadRole(e.Message) {
	case roleApplication, roleUnsupported, roleMutation:
		source.Info.Edit = ""
	case roleEncrypted:
		if e.Message.GetSecretEncryptedMessage().GetSecretEncType() == waE2E.SecretEncryptedMessage_MESSAGE_EDIT && source.Info.Edit == types.EditAttributeMessageEdit {
			source.Info.Edit = ""
		}
	}
	if e.Info.Chat == types.StatusBroadcastJID {
		if !e.Info.IsGroup {
			return err
		}
		source.Info.Chat = e.Info.Sender.ToNonAD()
		source.Info.IsGroup = false
	}
	return r.ignoreSource(source)
}

var errRequiresSDK = fmt.Errorf("requires online SDK processing")

// Preview uses the normal parsers without access to a store or client.
func Preview(ctx context.Context, e *events.Message, self, lid types.JID) string {
	if e == nil || e.Message == nil {
		return "invalid"
	}
	err := (Receiver{Self: self, LID: lid}).route(ctx, e, true)
	switch err {
	case nil:
		return "validated"
	case ErrUnsupportedContent:
		return "ignore"
	case errRequiresSDK:
		return "requires-sdk"
	case identity.ErrConflict:
		return "identity-conflict"
	default:
		return "validation-failed"
	}
}

// Only walk SDK-unwrapped single-child containers. Never interpret an
// arbitrary nested message (for example a quoted message) as the payload.
func applicationEnvelope(e *events.Message) bool {
	m := e.RawMessage
	for depth := 0; depth < 16 && oneContent(m); depth++ {
		if m == e.Message {
			return true
		}
		if device := m.DeviceSentMessage; device != nil {
			if depth != 0 || !e.Info.IsFromMe || device.GetDestinationJID() != e.Info.Chat.String() || len(device.ProtoReflect().GetUnknown()) != 0 {
				return false
			}
			m = device.GetMessage()
			continue
		}
		if payloadRole(m) != roleWrapper || m.EditedMessage != nil {
			return false
		}
		var next *waE2E.Message
		m.ProtoReflect().Range(func(f protoreflect.FieldDescriptor, v protoreflect.Value) bool {
			if f.Name() == "messageContextInfo" {
				return true
			}
			child, ok := v.Message().Interface().(*waE2E.FutureProofMessage)
			if ok && len(child.ProtoReflect().GetUnknown()) == 0 {
				next = child.GetMessage()
			}
			return false
		})
		m = next
	}
	return false
}

// Status is post-only. Some non-post actions use the protocol envelope;
// require an exact match so a co-bundled SDK control can never be retired.
func statusMutation(e *events.Message) bool {
	p := e.Message.GetProtocolMessage()
	if p == nil || p.Type == nil || p.GetKey().GetID() == "" {
		return false
	}
	want := &waE2E.ProtocolMessage{Type: p.Type, Key: p.Key, TimestampMS: p.TimestampMS}
	switch p.GetType() {
	case waE2E.ProtocolMessage_MESSAGE_EDIT:
		if e.Info.Edit != types.EditAttributeMessageEdit || p.GetTimestampMS() <= 0 || !ignorablePayload(p.EditedMessage) {
			return false
		}
		want.EditedMessage = p.EditedMessage
	case waE2E.ProtocolMessage_REVOKE:
		if e.Info.Edit != types.EditAttributeSenderRevoke {
			return false
		}
	default:
		return false
	}
	return proto.Equal(p, want)
}
