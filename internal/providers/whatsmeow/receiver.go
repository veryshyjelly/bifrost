package whatsmeow

import (
	"context"
	"fmt"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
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
	var u identity.NativeUpdate
	var err error
	switch {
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
