package whatsmeow

import (
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// These initial phone settings are not bridge operations or conversations.
// Match the entire raw packet: never consume a mixed, wrapped or future shape.
func (r Receiver) primaryMetadata(e *events.Message) bool {
	if !PrimaryPeer(e, r.Self, r.LID) {
		return false
	}
	p := e.Message.GetProtocolMessage()
	if setting := p.GetInitialSecurityNotificationSettingSync(); setting != nil {
		if setting.SecurityNotificationEnabled == nil {
			return false
		}
		return proto.Equal(e.Message, &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type:                                   waE2E.ProtocolMessage_INITIAL_SECURITY_NOTIFICATION_SETTING_SYNC.Enum(),
			InitialSecurityNotificationSettingSync: &waE2E.InitialSecurityNotificationSettingSync{SecurityNotificationEnabled: setting.SecurityNotificationEnabled},
		}})
	}
	q := p.GetPeerDataOperationRequestResponseMessage()
	if q.GetPeerDataOperationRequestType() != waE2E.PeerDataOperationRequestType_COMPANION_CANONICAL_USER_NONCE_FETCH || len(q.GetPeerDataOperationResult()) != 1 {
		return false
	}
	n := q.PeerDataOperationResult[0].GetCompanionCanonicalUserNonceFetchRequestResponse()
	if n.GetNonce() == "" || n.GetWaFbid() == "" || n.ForceRefresh == nil || len(n.ProtoReflect().GetUnknown()) != 0 {
		return false
	}
	want := &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_PEER_DATA_OPERATION_REQUEST_RESPONSE_MESSAGE.Enum(),
		PeerDataOperationRequestResponseMessage: &waE2E.PeerDataOperationRequestResponseMessage{
			PeerDataOperationRequestType: waE2E.PeerDataOperationRequestType_COMPANION_CANONICAL_USER_NONCE_FETCH.Enum(),
			PeerDataOperationResult:      []*waE2E.PeerDataOperationRequestResponseMessage_PeerDataOperationResult{{CompanionCanonicalUserNonceFetchRequestResponse: n}},
		},
	}}
	return proto.Equal(e.Message, want)
}

// PrimaryPeer checks the original authenticated phone envelope, not fields
// inside a peer-supplied protobuf or a forwarded wrapper.
func PrimaryPeer(e *events.Message, self, lid types.JID) bool {
	if e == nil || e.Message == nil || self.IsEmpty() {
		return false
	}
	i := e.Info
	if i.ID == "" || i.Category != "peer" || !i.IsFromMe || i.IsGroup || i.Sender.Device != 0 || i.Chat != i.Sender || i.Edit != "" || e.RawMessage != e.Message {
		return false
	}
	if i.Sender.IsEmpty() || (i.Sender != self.ToNonAD() && i.Sender != lid.ToNonAD()) {
		return false
	}
	return true
}

// The badge and label are presentation metadata, not roster or identity evidence.
// Match the entire packet before allowing the inbox to retire its ciphertext.
func (r Receiver) groupMemberLabel(e *events.Message) error {
	label := e.Message.GetProtocolMessage().GetMemberLabel()
	if label == nil || !e.Info.IsGroup || e.Info.Chat.Server != types.GroupServer || e.Info.Category == "peer" || e.RawMessage != e.Message {
		return delivery.ErrUnsupported
	}
	if _, err := sourceIdentity(e, r.Self, r.LID); err != nil {
		return err
	}
	want := &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type:        waE2E.ProtocolMessage_GROUP_MEMBER_LABEL_CHANGE.Enum(),
		MemberLabel: &waE2E.MemberLabel{Label: label.Label, LabelTimestamp: label.LabelTimestamp, ShowAdminBadge: label.ShowAdminBadge},
	}}
	// WhatsMeow may attach a message secret to standalone label metadata.
	// Match only that field; never copy the entire context into the allowlist.
	if c := e.Message.GetMessageContextInfo(); c != nil && len(c.MessageSecret) > 0 {
		want.MessageContextInfo = &waE2E.MessageContextInfo{MessageSecret: c.MessageSecret}
	}
	if !proto.Equal(e.Message, want) {
		return delivery.ErrUnsupported
	}
	return nil
}
