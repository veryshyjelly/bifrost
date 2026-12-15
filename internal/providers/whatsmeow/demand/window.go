// Package demand assembles authenticated on-demand history replies. It neither
// sends requests nor establishes that a supplied anchor is the latest message.
package demand

import (
	"context"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	hs "go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// A rejected read has not sent a delivery packet. Fail the fetch and release
// its live hold, without scheduling another peer request or a send review.
type fetchError string

func (e fetchError) Error() string                              { return string(e) }
func (fetchError) DeliveryOutcome() (bool, bool, time.Duration) { return false, false, 0 }

const (
	ErrEvidence   fetchError = "invalid on-demand history evidence"
	ErrIncomplete fetchError = "incomplete on-demand history"
)

// Scope binds phone responses to one authorized import.
type Scope struct {
	Account, Session, Run string
	Chat                  types.JID
}

// Anchor is metadata only. It cannot supply an import row.
type Anchor struct {
	Chat      types.JID
	ID        string
	Timestamp uint64
	FromMe    bool
}

func (a Anchor) valid(s Scope) bool {
	return a.Chat == s.Chat && a.ID != "" && len(a.ID) <= 1024 && a.Timestamp > 0 && a.Timestamp <= 9007199254740
}

func anchor(s Scope, m *waWeb.WebMessageInfo) Anchor {
	return Anchor{Chat: s.Chat, ID: m.GetKey().GetID(), Timestamp: m.GetMessageTimestamp(), FromMe: m.GetKey().GetFromMe()}
}

type Window struct {
	scope     Scope
	count     int
	committed int
	oldest    Anchor
	messages  map[string]*waWeb.WebMessageInfo
	request   string
	issued    map[string]bool
	known     map[string]Anchor
	bytes     int
	limit     int
	chunks    map[uint32]*hs.HistorySync
	exhausted bool
	blocked   bool
}

func ValidMessage(scope Scope, m *waWeb.WebMessageInfo) bool {
	k := m.GetKey()
	return k != nil && k.GetRemoteJID() == scope.Chat.String() && k.FromMe != nil && anchor(scope, m).valid(scope) && m.GetMessage() != nil
}

// New starts empty even for count=1. The first complete phone response must
// include the verified newest message; a before-only page cannot replace it.
func New(scope Scope, count int, head Anchor, known []Anchor) (*Window, error) {
	chat := scope.Chat
	if chat != chat.ToNonAD() || (chat.Server != types.DefaultUserServer && chat.Server != types.HiddenUserServer && chat.Server != types.GroupServer) || chat.User == "" || scope.Account == "" || scope.Session == "" || scope.Run == "" || count < 1 || count > 2000 || !head.valid(scope) || len(known) > 2000 {
		return nil, ErrEvidence
	}
	witnesses := make(map[string]Anchor, len(known)+1)
	witnesses[head.ID] = head
	for _, m := range known {
		if !m.valid(scope) || m.Timestamp >= head.Timestamp || witnesses[m.ID].ID != "" {
			return nil, ErrEvidence
		}
		witnesses[m.ID] = m
	}
	return &Window{known: witnesses, scope: scope, count: count, oldest: head, issued: map[string]bool{}, messages: map[string]*waWeb.WebMessageInfo{}}, nil
}

// Discard drops references to all staged content. The fetch owner must defer
// this at creation, including on timeout, cancellation and successful freeze.
func (w *Window) Discard() {
	w.blocked = true
	w.chunks = nil
	w.messages = nil
	w.known = nil
	w.issued = nil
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
	key := w.oldest
	anchor := &types.MessageInfo{ID: key.ID, Timestamp: time.Unix(int64(key.Timestamp), 0),
		MessageSource: types.MessageSource{Chat: w.scope.Chat, IsFromMe: key.FromMe}}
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
		w.Discard()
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
			if m.GetMessageTimestamp() >= w.oldest.Timestamp && !(len(w.messages) == 0 && id == w.oldest.ID) {
				return ErrEvidence
			}
			fresh[id] = m
			if m.GetMessageTimestamp() < oldest.Timestamp {
				oldest = anchor(w.scope, m)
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
				if anchor(w.scope, got) != m {
					return ErrEvidence
				}
			} else if exhausted || m.Timestamp >= oldest.Timestamp {
				return ErrIncomplete
			}
		}
		w.exhausted = exhausted
		for id, m := range fresh {
			delete(w.known, id)
			w.messages[id] = m
		}
		w.committed = len(w.messages)
		w.oldest = oldest
		w.request = ""
		w.chunks = nil
	}
	return nil
}

// Progress exposes only committed cursor state, not partial message bodies.
func (w *Window) Progress() (pending string, count int, oldest string, exhausted bool) {
	return w.request, w.committed, w.oldest.ID, w.exhausted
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
