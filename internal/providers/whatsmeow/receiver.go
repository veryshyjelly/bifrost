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
// Inbox.Handoff. An unsupported packet must remain encrypted at its conversation head.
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
	if err := ctx.Err(); err != nil {
		return err
	}
	m := e.Message
	if m.ImageMessage.GetViewOnce() || m.VideoMessage.GetViewOnce() || m.AudioMessage.GetViewOnce() || e.IsViewOnce {
		return r.holdPrivateMedia(e)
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
		return r.statusPage(ctx, e)
	case m.ImageMessage != nil || m.VideoMessage != nil || m.AudioMessage != nil || m.DocumentMessage != nil || m.StickerMessage != nil:
		n, media, err := incomingMedia(e, r.Self, r.LID)
		if err != nil {
			return err
		}
		_, err = r.Store.AdmitNativeMedia(ctx, r.Fingerprint, r.Session, n, media)
		return err
	case e.Info.Chat == types.StatusBroadcastJID:
		if m.TemplateMessage != nil && !e.Info.IsFromMe && e.Info.IsGroup {
			author := *e
			author.Info.Chat = e.Info.Sender.ToNonAD()
			author.Info.IsGroup = false
			if _, err := sourceIdentity(&author, r.Self, r.LID); err != nil {
				return err
			}
			return unsupportedChat(e)
		}
		u, err = TextStatus(e, r.Self, r.LID)
	case m.PollUpdateMessage != nil:
		u, err = IncomingVote(ctx, r.Votes, e, r.Self, r.LID)
	case m.ProtocolMessage != nil || m.ReactionMessage != nil:
		u, err = Update(e, r.Self, r.LID)
	case m.Conversation != nil || m.ExtendedTextMessage != nil:
		n, err := Text(e, r.Self, r.LID)
		if err != nil {
			return err
		}
		_, err = r.Store.AdmitNativeText(ctx, r.Fingerprint, r.Session, n)
		return err
	default:
		n, err := Structured(e, r.Self, r.LID)
		if err != nil {
			return err
		}
		_, err = r.Store.AdmitNativeStructured(ctx, r.Fingerprint, r.Session, n)
		return err
	}
	if err != nil {
		return err
	}
	_, err = r.Store.AdmitNativeUpdate(ctx, r.Fingerprint, r.Session, u)
	return err
}

// Validate identity without ever admitting a private payload. Accept only an
// exact SDK-unwrapped view-once child, not arbitrary nested wrappers.
func (r Receiver) holdPrivateMedia(e *events.Message) error {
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
	if _, err := sourceIdentity(&source, r.Self, r.LID); err != nil {
		return err
	}
	return ErrUnsupportedContent
}
