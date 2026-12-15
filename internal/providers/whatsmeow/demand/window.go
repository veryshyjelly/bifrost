// Package demand assembles authenticated on-demand history replies. It neither
// sends requests nor establishes that a supplied anchor is the latest message.
package demand

import (
	"context"
	"errors"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	hs "go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

var ErrEvidence = errors.New("invalid on-demand history evidence")
var ErrIncomplete = errors.New("incomplete on-demand history")

// One verified, contiguous newest message counts towards the requested total.
// Only one peer request is outstanding; preparing it does not authorize a send.
type Scope struct {
	Account, Session, Run string
	Chat                  types.JID
}
type Window struct {
	scope     Scope
	count     int
	oldest    *waWeb.WebMessageInfo
	messages  map[string]*waWeb.WebMessageInfo
	request   string
	issued    map[string]bool
	known     map[string]*waWeb.WebMessageInfo
	bytes     int
	limit     int
	chunks    map[uint32]*hs.HistorySync
	exhausted bool
	blocked   bool
}

func ValidMessage(scope Scope, m *waWeb.WebMessageInfo) bool {
	k := m.GetKey()
	return k.GetRemoteJID() == scope.Chat.String() && k.GetID() != "" && k.FromMe != nil &&
		m.GetMessageTimestamp() > 0 && m.GetMessageTimestamp() <= 9007199254740 && m.GetMessage() != nil
}

func New(scope Scope, count int, head *waWeb.WebMessageInfo, known []*waWeb.WebMessageInfo) (*Window, error) {
	if scope.Chat != scope.Chat.ToNonAD() || (scope.Chat.Server != types.DefaultUserServer && scope.Chat.Server != types.HiddenUserServer && scope.Chat.Server != types.GroupServer) || scope.Chat.User == "" || scope.Account == "" || scope.Session == "" || scope.Run == "" ||
		count < 1 || count > 2000 || !ValidMessage(scope, head) {
		return nil, ErrEvidence
	}
	// Known predecessors are independent evidence, never filler for a gap.
	if len(known) > 2000 {
		return nil, ErrEvidence
	}
	size := proto.Size(head)
	witnesses := make(map[string]*waWeb.WebMessageInfo, len(known))
	for _, m := range known {
		if !ValidMessage(scope, m) || m.GetMessageTimestamp() >= head.GetMessageTimestamp() || m.Key.GetID() == head.Key.GetID() || witnesses[m.Key.GetID()] != nil {
			return nil, ErrEvidence
		}
		size += proto.Size(m)
		if size > maxBytes {
			return nil, ErrEvidence
		}
		witnesses[m.Key.GetID()] = proto.CloneOf(m)
	}
	if size > maxBytes {
		return nil, ErrEvidence
	}
	head = proto.CloneOf(head)
	return &Window{known: witnesses, bytes: size, scope: scope, count: count, oldest: head, issued: map[string]bool{},
		messages: map[string]*waWeb.WebMessageInfo{head.Key.GetID(): head}}, nil
}

func (w *Window) Ready() bool {
	return w.count > 0 && !w.blocked && w.request == "" && (len(w.messages) == w.count || w.exhausted)
}

const maxBytes = 32 << 20

type Builder interface {
	BuildHistorySyncRequest(*types.MessageInfo, int) *waE2E.Message
}

func (w *Window) Prepare(c Builder, requestID string) (*waE2E.Message, error) {
	if w.count == 0 || c == nil || w.blocked || w.request != "" || requestID == "" || w.issued[requestID] || w.Ready() {
		return nil, ErrEvidence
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

func (w *Window) Accept(ctx context.Context, scope Scope, n *waE2E.HistorySyncNotification, page *hs.HistorySync) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if w.blocked || scope != w.scope || !matchesDemandRequest(n, w.request) {
		return ErrEvidence
	}
	if err := w.addChunk(n, page); err != nil {
		// Do not continue assembling a disputed response from its remaining chunks.
		w.blocked = true
		return err
	}
	return nil
}

func (w *Window) addChunk(n *waE2E.HistorySyncNotification, page *hs.HistorySync) error {
	if n.GetSyncType() != waE2E.HistorySyncType_ON_DEMAND || page.GetSyncType() != hs.HistorySync_ON_DEMAND ||
		n.GetMessageAccessStatus() != nil && !n.GetMessageAccessStatus().GetCompleteAccessGranted() ||
		page.ChunkOrder == nil || (n.ChunkOrder != nil && n.GetChunkOrder() != page.GetChunkOrder()) ||
		page.GetChunkOrder() >= 50 || len(page.Conversations) != 1 || len(page.StatusV3Messages) != 0 {
		return ErrEvidence
	}
	chat := page.Conversations[0]
	if chat.GetID() != w.scope.Chat.String() || len(chat.Messages) > w.limit {
		return ErrEvidence
	}
	for _, row := range chat.Messages {
		if !ValidMessage(w.scope, row.GetMessage()) {
			return ErrEvidence
		}
	}
	index := page.GetChunkOrder()
	if prior, ok := w.chunks[index]; ok {
		if !proto.Equal(prior, page) {
			return ErrEvidence
		}
		return nil
	}
	size := proto.Size(page)
	if size > maxBytes-w.bytes {
		return ErrEvidence
	}
	w.bytes += size
	w.chunks[index] = proto.CloneOf(page)
	return w.advance()
}

// Reassemble one response only after its final chunk and every preceding
// chunk are present. No partially assembled data may change the cursor.
func (w *Window) advance() error {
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
					return ErrEvidence
				}
				continue
			}
			if m.GetMessageTimestamp() >= w.oldest.GetMessageTimestamp() {
				return ErrEvidence
			}
			fresh[id] = m
			if m.GetMessageTimestamp() < oldest.GetMessageTimestamp() {
				oldest = m
			}
		}
		if len(fresh) > w.limit {
			return ErrEvidence
		}
		if chat.EndOfHistoryTransferType == nil {
			if chat.GetEndOfHistoryTransfer() {
				return ErrEvidence
			}
			continue
		}
		if i+1 != len(w.chunks) {
			return ErrEvidence
		}
		exhausted := false
		switch chat.GetEndOfHistoryTransferType() {
		case hs.Conversation_COMPLETE_AND_NO_MORE_MESSAGE_REMAIN_ON_PRIMARY:
			if !chat.GetEndOfHistoryTransfer() {
				return ErrEvidence
			}
			exhausted = true
		case hs.Conversation_COMPLETE_ON_DEMAND_SYNC_BUT_MORE_MSG_REMAIN_ON_PRIMARY:
			// An empty response with MORE was observed even at 100% progress.
			if len(fresh) == 0 && len(chat.Messages) == 0 && !chat.GetEndOfHistoryTransfer() {
				return ErrIncomplete
			}
			if chat.GetEndOfHistoryTransfer() || len(fresh) == 0 {
				return ErrEvidence
			}
		default:
			return ErrEvidence
		}
		// A terminal marker cannot overrule a known missing predecessor.
		for id, m := range w.known {
			if got := fresh[id]; got != nil {
				if !proto.Equal(got, m) {
					return ErrEvidence
				}
			} else if exhausted || m.GetMessageTimestamp() >= oldest.GetMessageTimestamp() {
				return ErrIncomplete
			}
		}
		w.exhausted = exhausted
		for id, m := range fresh {
			delete(w.known, id)
			w.messages[id] = m
		}
		w.oldest = oldest
		w.request = ""
		w.chunks = nil
	}
	return nil
}

// Progress exposes only committed cursor state, not partial message bodies.
func (w *Window) Progress() (pending string, count int, oldest string, exhausted bool) {
	return w.request, len(w.messages), w.oldest.GetKey().GetID(), w.exhausted
}

// Rows returns a detached, unordered candidate only after all requests close.
// The caller must still verify source completeness and apply bridge ordering.
func (w *Window) Rows(ctx context.Context) (map[string]*waWeb.WebMessageInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !w.Ready() {
		return nil, ErrIncomplete
	}
	rows := make(map[string]*waWeb.WebMessageInfo, len(w.messages))
	for id, m := range w.messages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rows[id] = proto.CloneOf(m)
	}
	return rows, nil
}
