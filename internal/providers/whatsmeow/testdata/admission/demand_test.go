// Offline task 2.4 experiment. No sends or provider selection. See on-demand.md
// for the observed envelope and unverified pagination assumptions.
package whatsmeow

import (
	"context"
	"errors"
	"time"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/history"
	"go.mau.fi/whatsmeow/proto/waE2E"
	hs "go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

var errIncomplete = errors.New("incomplete on-demand history")

// One verified, contiguous newest message counts towards the requested total.
// Only one peer request is outstanding; preparing it does not authorize a send.
type demandScope struct {
	Account, Session, Run string
	Chat                  types.JID
}
type demandWindow struct {
	scope     demandScope
	count     int
	oldest    *waWeb.WebMessageInfo
	messages  map[string]*waWeb.WebMessageInfo
	request   string
	issued    map[string]bool
	limit     int
	chunks    map[uint32]*hs.HistorySync
	exhausted bool
	blocked   bool
}

func validDemandMessage(scope demandScope, m *waWeb.WebMessageInfo) bool {
	k := m.GetKey()
	return k.GetRemoteJID() == scope.Chat.String() && k.GetID() != "" && k.FromMe != nil &&
		int64(m.GetMessageTimestamp()) > 0 && m.GetMessage() != nil
}

func newDemand(scope demandScope, count int, head *waWeb.WebMessageInfo) (*demandWindow, error) {
	if scope.Account == "" || scope.Session == "" || scope.Run == "" || scope.Chat.IsEmpty() ||
		count < 1 || count > 2000 || !validDemandMessage(scope, head) {
		return nil, errEvidence
	}
	head = proto.CloneOf(head)
	return &demandWindow{scope: scope, count: count, oldest: head, issued: map[string]bool{},
		messages: map[string]*waWeb.WebMessageInfo{head.Key.GetID(): head}}, nil
}

func (w *demandWindow) ready() bool {
	return !w.blocked && w.request == "" && (len(w.messages) == w.count || w.exhausted)
}

func (w *demandWindow) prepare(c *Client, requestID string) (*waE2E.Message, error) {
	if w.blocked || w.request != "" || requestID == "" || w.issued[requestID] || w.ready() {
		return nil, errEvidence
	}
	key := w.oldest.Key
	anchor := &types.MessageInfo{ID: key.GetID(), Timestamp: time.Unix(int64(w.oldest.GetMessageTimestamp()), 0),
		MessageSource: types.MessageSource{Chat: w.scope.Chat, IsFromMe: key.GetFromMe()}}
	w.issued[requestID] = true
	w.request = requestID
	w.limit = min(50, w.count-len(w.messages))
	w.chunks = make(map[uint32]*hs.HistorySync)
	return c.BuildHistorySyncRequest(anchor, w.limit), nil
}

// The secondary phone echoed the peer request ID, not our local run ID.
// Keep the original-ID-only fixture, but do not let either field override
// a different supplied ID. Never infer correlation from order or progress.
func matchesDemandRequest(n *waE2E.HistorySyncNotification, request string) bool {
	if request == "" || n == nil || (n.OriginalMessageID == nil && n.PeerDataRequestSessionID == nil) {
		return false
	}
	return (n.OriginalMessageID == nil || n.GetOriginalMessageID() == request) &&
		(n.PeerDataRequestSessionID == nil || n.GetPeerDataRequestSessionID() == request)
}

func (w *demandWindow) accept(ctx context.Context, scope demandScope, n *waE2E.HistorySyncNotification, page *hs.HistorySync) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if w.blocked || scope != w.scope || !matchesDemandRequest(n, w.request) {
		return errEvidence
	}
	if err := w.addChunk(n, page); err != nil {
		// Do not continue assembling a disputed response from its remaining chunks.
		w.blocked = true
		return err
	}
	return nil
}

func (w *demandWindow) addChunk(n *waE2E.HistorySyncNotification, page *hs.HistorySync) error {
	if n.GetSyncType() != waE2E.HistorySyncType_ON_DEMAND || page.GetSyncType() != hs.HistorySync_ON_DEMAND ||
		n.GetMessageAccessStatus() != nil && !n.GetMessageAccessStatus().GetCompleteAccessGranted() ||
		page.ChunkOrder == nil || (n.ChunkOrder != nil && n.GetChunkOrder() != page.GetChunkOrder()) ||
		page.GetChunkOrder() >= 50 || len(page.Conversations) != 1 {
		return errEvidence
	}
	chat := page.Conversations[0]
	if chat.GetID() != w.scope.Chat.String() || len(chat.Messages) > w.limit {
		return errEvidence
	}
	for _, row := range chat.Messages {
		if !validDemandMessage(w.scope, row.GetMessage()) {
			return errEvidence
		}
	}
	index := page.GetChunkOrder()
	if prior, ok := w.chunks[index]; ok {
		if !proto.Equal(prior, page) {
			return errEvidence
		}
		return nil
	}
	w.chunks[index] = proto.CloneOf(page)
	return w.advance()
}

// Reassemble one response only after its final chunk and every preceding
// chunk are present. No partially assembled data may change the cursor.
func (w *demandWindow) advance() error {
	fresh := map[string]*waWeb.WebMessageInfo{}
	oldest := w.oldest
	for i := range len(w.chunks) {
		page := w.chunks[uint32(i)]
		if page == nil {
			return nil
		}
		chat := page.Conversations[0]
		for _, row := range chat.Messages {
			m := row.Message
			id := m.Key.GetID()
			prior := w.messages[id]
			if prior == nil {
				prior = fresh[id]
			}
			if prior != nil {
				if !proto.Equal(prior, m) {
					return errEvidence
				}
				continue
			}
			if m.GetMessageTimestamp() >= w.oldest.GetMessageTimestamp() {
				return errEvidence
			}
			fresh[id] = m
			if m.GetMessageTimestamp() < oldest.GetMessageTimestamp() {
				oldest = m
			}
		}
		if len(fresh) > w.limit {
			return errEvidence
		}
		if chat.EndOfHistoryTransferType == nil {
			continue
		}
		if i+1 != len(w.chunks) {
			return errEvidence
		}
		switch chat.GetEndOfHistoryTransferType() {
		case hs.Conversation_COMPLETE_AND_NO_MORE_MESSAGE_REMAIN_ON_PRIMARY:
			if !chat.GetEndOfHistoryTransfer() {
				return errEvidence
			}
			w.exhausted = true
		case hs.Conversation_COMPLETE_ON_DEMAND_SYNC_BUT_MORE_MSG_REMAIN_ON_PRIMARY:
			// An empty response with MORE was observed even at 100% progress.
			if len(fresh) == 0 && len(chat.Messages) == 0 && !chat.GetEndOfHistoryTransfer() {
				return errIncomplete
			}
			if chat.GetEndOfHistoryTransfer() || len(fresh) == 0 {
				return errEvidence
			}
		default:
			return errEvidence
		}
		for id, m := range fresh {
			w.messages[id] = m
		}
		w.oldest = oldest
		w.request = ""
		w.chunks = nil
	}
	return nil
}

// Only the reference ordering projection, never a production relay payload.
func (w *demandWindow) ordered(ctx context.Context) ([]sdk.ChatHistoryMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !w.ready() {
		return nil, errIncomplete
	}
	return orderFixtureMessages(w.scope, w.messages), nil
}

func orderFixtureMessages(scope demandScope, messages map[string]*waWeb.WebMessageInfo) []sdk.ChatHistoryMessage {
	rows := make([]sdk.ChatHistoryMessage, 0, len(messages))
	for id, m := range messages {
		row := sdk.ChatHistoryMessage{ID: id, ChatID: scope.Chat.String(), Timestamp: int64(m.GetMessageTimestamp()), FromMe: m.Key.GetFromMe()}
		if parent := m.Message.GetExtendedTextMessage().GetContextInfo().GetStanzaID(); parent != "" {
			row.QuotedMessage = &sdk.QuotedMessage{ID: parent}
		}
		rows = append(rows, row)
	}
	return history.Ordered(rows)
}
