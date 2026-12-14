package whatsmeow

import (
	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Update handles only sender-authored edits/revokes and reaction deltas.
// The SDK's sender-revoke attribute also appears on a removed reaction.
func Update(e *events.Message, self, lid types.JID) (identity.NativeUpdate, error) {
	var zero identity.NativeUpdate
	if e == nil || !oneContent(e.Message) {
		return zero, delivery.ErrInvalid
	}
	outer := *e
	outer.IsEdit = false
	outer.Info.Edit = ""
	src, err := sourceIdentity(&outer, self, lid)
	if err != nil {
		return zero, err
	}
	n := identity.NativeUpdate{NativeText: src}
	var k *waCommon.MessageKey
	p, r := e.Message.ProtocolMessage, e.Message.ReactionMessage
	switch {
	case r != nil && !e.IsEdit && r.Text != nil:
		if e.Info.Edit != "" && (e.Info.Edit != types.EditAttributeSenderRevoke || r.GetText() != "") {
			return zero, delivery.ErrUnsupported
		}
		n.Event = sdk.EventMessageReaction
		n.Body = r.GetText()
		k = r.GetKey()
	case p != nil && p.Type != nil && p.GetType() == waE2E.ProtocolMessage_MESSAGE_EDIT && e.IsEdit && e.Info.Edit == types.EditAttributeMessageEdit && p.GetTimestampMS() > 0:
		outer.Message = p.EditedMessage
		text, err := Text(&outer, self, lid)
		if err != nil {
			return zero, err
		}
		n.Event = sdk.EventMessageEdited
		n.Body = text.Body
		n.Mentions = text.Mentions
		k = p.GetKey()
	case p != nil && p.Type != nil && p.GetType() == waE2E.ProtocolMessage_REVOKE && !e.IsEdit && e.Info.Edit == types.EditAttributeSenderRevoke:
		n.Event = sdk.EventMessageRevoked
		k = p.GetKey()
	default:
		return zero, delivery.ErrUnsupported
	}
	if k == nil || k.FromMe == nil || k.GetID() == "" || k.GetID() == n.Stanza {
		return zero, delivery.ErrInvalid
	}
	n.Target = k.GetID()
	// A remote sender addresses a DM to our device, not to its own chat ID.
	if !e.Info.IsGroup && !n.Own {
		remote := parsePerson(k.GetRemoteJID())
		if remote == "" || remote != n.Self && remote != person(lid) {
			return zero, identity.ErrConflict
		}
	} else if k.GetRemoteJID() != e.Info.Chat.String() {
		return zero, identity.ErrConflict
	}
	if k.GetFromMe() {
		if k.GetParticipant() != "" {
			return zero, identity.ErrConflict
		}
		n.Author = n.Sender
	} else if n.Event != sdk.EventMessageReaction {
		return zero, identity.ErrConflict
	} else if e.Info.IsGroup {
		n.Author = parsePerson(k.GetParticipant())
		if n.Author == "" {
			return zero, identity.ErrConflict
		}
		if n.Author == person(lid) {
			n.Author = n.Self
		}
	} else {
		if k.GetParticipant() != "" {
			return zero, identity.ErrConflict
		}
		n.Author = n.Self
		if n.Own {
			n.Author = n.Chat
		}
	}
	return n, nil
}
