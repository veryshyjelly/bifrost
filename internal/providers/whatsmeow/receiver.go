package whatsmeow

import (
	"context"
	"fmt"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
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
	if e.RawMessage != e.Message || e.Info.Category == "peer" || !ignorablePayload(e.Message) {
		return err
	}
	source := *e
	// Validate only the sender on this copy. A secret edit can carry the
	// SDK's edit attribute, but must never enter ordinary edit admission.
	if e.Message.GetSecretEncryptedMessage().GetSecretEncType() == waE2E.SecretEncryptedMessage_MESSAGE_EDIT && source.Info.Edit == types.EditAttributeMessageEdit {
		source.Info.Edit = ""
	}
	if e.Info.Chat == types.StatusBroadcastJID {
		if e.Info.IsFromMe || !e.Info.IsGroup {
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
