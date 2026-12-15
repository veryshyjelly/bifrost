package whatsmeow

import (
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// The primary phone supplies a canonical-user nonce on initial login. This is
// device metadata, not a conversation or a response to a bridge operation.
// Match the entire raw packet: never consume a mixed, wrapped or future shape.
func (r Receiver) canonicalNonce(e *events.Message) bool {
	i := e.Info
	if i.ID == "" || i.Category != "peer" || !i.IsFromMe || i.IsGroup || i.Sender.Device != 0 || i.Chat != i.Sender || i.Edit != "" || e.RawMessage != e.Message {
		return false
	}
	if i.Sender.IsEmpty() || (i.Sender != r.Self.ToNonAD() && i.Sender != r.LID.ToNonAD()) {
		return false
	}
	q := e.Message.GetProtocolMessage().GetPeerDataOperationRequestResponseMessage()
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
