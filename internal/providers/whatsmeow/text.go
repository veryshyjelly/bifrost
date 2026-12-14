// Package whatsmeow adapts the isolated native candidate to bridge values.
package whatsmeow

import (
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func person(j types.JID) string {
	if j.Server != types.DefaultUserServer && j.Server != types.HiddenUserServer {
		return ""
	}
	id := identity.Normalize(j.ToNonAD().String())
	if !identity.IsPerson(id) {
		return ""
	}
	return id
}
func parsePerson(raw string) string {
	j, err := types.ParseJID(raw)
	if err != nil || j.String() != raw {
		return ""
	}
	return person(j)
}

// Text accepts only a single ordinary text payload. Never demote a mutation,
// Status, attachment, view-once or unknown payload to an ordinary message.
func Text(e *events.Message, self, lid types.JID) (identity.NativeText, error) {
	n, err := sourceIdentity(e, self, lid)
	if err != nil {
		return n, err
	}
	var zero identity.NativeText
	m := e.Message
	if !oneContent(m) || m.Conversation == nil && m.ExtendedTextMessage == nil {
		return zero, delivery.ErrUnsupported
	}
	n.Body = m.GetConversation()
	if text := m.GetExtendedTextMessage(); text != nil {
		n.Body = text.GetText()
		c := text.GetContextInfo()
		if err := applyContext(&n, c, e.Info.Chat, lid); err != nil {
			return zero, err
		}
	}
	if n.Body == "" {
		return zero, delivery.ErrInvalid
	}
	return n, nil
}

func sourceIdentity(e *events.Message, self, lid types.JID) (identity.NativeText, error) {
	var zero identity.NativeText
	if e == nil || e.Message == nil || e.Info.ID == "" || self.Server != types.DefaultUserServer || person(self) == "" || (!lid.IsEmpty() && lid.Server != types.HiddenUserServer) {
		return zero, delivery.ErrInvalid
	}
	info := e.Info
	if e.IsEdit || info.Edit != "" || e.IsViewOnce || e.IsViewOnceV2 || e.IsViewOnceV2Extension || info.IsIncomingBroadcast() || info.Multicast || info.IsGroup != (info.Chat.Server == types.GroupServer) {
		return zero, delivery.ErrUnsupported
	}
	n := identity.NativeText{Chat: person(info.Chat), Sender: person(info.Sender), Self: person(self), Stanza: info.ID, Own: info.IsFromMe, Timestamp: info.Timestamp.Unix()}
	if info.IsGroup && info.Chat.User != "" && info.Chat == info.Chat.ToNonAD() {
		n.Chat = info.Chat.String()
	}
	if n.Chat == "" || n.Sender == "" {
		return zero, delivery.ErrUnsupported
	}
	if n.Own != (n.Sender == n.Self || n.Sender == person(lid)) {
		return zero, identity.ErrConflict
	}
	if n.Own {
		n.Sender = n.Self
	} else {
		n.Name = info.PushName
		if !info.IsGroup && n.Chat != n.Sender {
			return zero, identity.ErrConflict
		}
		if info.Sender.Server == types.HiddenUserServer && info.SenderAlt.Server == types.DefaultUserServer {
			if _, ok := identity.PhoneID(info.SenderAlt.User); !ok {
				return zero, identity.ErrConflict
			}
			n.SenderPhone = info.SenderAlt.User
		}
	}
	if n.Timestamp <= 0 {
		return zero, delivery.ErrInvalid
	}
	return n, nil
}
func applyContext(n *identity.NativeText, c *waE2E.ContextInfo, chat, lid types.JID) error {
	n.Quote = c.GetStanzaID()
	if n.Quote != "" {
		n.QuoteSender = parsePerson(c.GetParticipant())
		if n.QuoteSender == "" || c.GetRemoteJID() != "" && c.GetRemoteJID() != chat.String() {
			return delivery.ErrUnsupported
		}
		if n.QuoteSender == person(lid) {
			n.QuoteSender = n.Self
		}
	}
	for _, raw := range c.GetMentionedJID() {
		id := parsePerson(raw)
		if id == "" {
			return delivery.ErrUnsupported
		}
		n.Mentions = append(n.Mentions, id)
	}
	return nil
}
