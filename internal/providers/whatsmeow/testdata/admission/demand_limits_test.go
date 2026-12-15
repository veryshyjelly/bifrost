package whatsmeow

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	hs "go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"google.golang.org/protobuf/proto"
)

func pendingDemand(t *testing.T) *demandWindow {
	t.Helper()
	w, err := newDemand(fixtureScope(), 20, demandRow(20))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Prepare(&Client{}, "first"); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestInboxDemandMissingAnchor(t *testing.T) {
	foreign := demandRow(20)
	foreign.Key.RemoteJID = proto.String("789@lid")
	unknown := demandRow(20)
	unknown.Key.FromMe = nil
	undated := demandRow(20)
	undated.MessageTimestamp = nil
	noID := demandRow(20)
	noID.Key.ID = nil
	for _, head := range []*waWeb.WebMessageInfo{nil, {}, foreign, unknown, undated, noID} {
		if w, err := newDemand(fixtureScope(), 20, head); w != nil || !errors.Is(err, errEvidence) {
			t.Fatal("unverified anchor accepted")
		}
	}
}

func TestInboxDemandIncomplete(t *testing.T) {
	w := pendingDemand(t)
	requireIncomplete(t, w) // no response
	for _, reason := range []string{"cancel", "deadline"} {
		var ctx context.Context
		var cancel context.CancelFunc
		if reason == "cancel" {
			ctx, cancel = context.WithCancel(t.Context())
		} else {
			ctx, cancel = context.WithDeadline(t.Context(), time.Unix(1, 0))
		}
		cancel()
		if err := w.accept(ctx, w.scope, demandNotice("first", 0), demandChunk(0, 19, 1, true)); !errors.Is(err, ctx.Err()) {
			t.Fatal(reason, err)
		}
		if got, err := w.ordered(ctx); got != nil || !errors.Is(err, ctx.Err()) {
			t.Fatal(reason, err)
		}
		requireIncomplete(t, w)
	}
	// Progress and even the requested number of rows do not close a response.
	n := demandNotice("first", 0)
	n.Progress = proto.Uint32(100)
	chunk := demandChunk(0, 19, 1, false)
	chunk.Progress = proto.Uint32(100)
	if err := w.accept(t.Context(), w.scope, n, chunk); err != nil {
		t.Fatal(err)
	}
	requireIncomplete(t, w)
	if err := w.accept(t.Context(), w.scope, demandNotice("first", 2), demandChunk(2, 1, 1, true)); err != nil {
		t.Fatal(err)
	}
	requireIncomplete(t, w) // still missing chunk one
}

func TestInboxDemandRefusal(t *testing.T) {
	for _, fault := range []string{"account", "session", "run", "request", "unbound", "peer-session", "foreign-chat", "foreign-row", "recent", "denied", "restricted", "chunk-mismatch", "conflicting-chunk", "conflicting-row", "no-progress", "false-end", "overflow", "newer"} {
		t.Run(fault, func(t *testing.T) {
			w := pendingDemand(t)
			scope := w.scope
			ctx := t.Context()
			n := demandNotice("first", 0)
			page := demandChunk(0, 19, 1, true)
			chat := page.Conversations[0]
			switch fault {
			case "account":
				scope.Account = "other"
			case "session":
				scope.Session = "other"
			case "run":
				scope.Run = "other"
			case "request":
				n.OriginalMessageID = proto.String("other")
			case "unbound":
				n.OriginalMessageID = nil
			case "peer-session":
				n.PeerDataRequestSessionID = proto.String("other")
			case "foreign-chat":
				chat.ID = proto.String("789@lid")
			case "foreign-row":
				chat.Messages[0].Message.Key.RemoteJID = proto.String("789@lid")
			case "recent":
				page.SyncType = hs.HistorySync_RECENT.Enum()
			case "denied":
				n.MessageAccessStatus = &waE2E.HistorySyncMessageAccessStatus{CompleteAccessGranted: proto.Bool(false)}
			case "restricted":
				chat.EndOfHistoryTransferType = hs.Conversation_COMPLETE_ON_DEMAND_SYNC_WITH_MORE_MSG_ON_PRIMARY_BUT_NO_ACCESS.Enum()
			case "chunk-mismatch":
				n.ChunkOrder = proto.Uint32(1)
			case "conflicting-chunk":
				if err := w.accept(ctx, scope, n, demandChunk(0, 19, 10, false)); err != nil {
					t.Fatal(err)
				}
			case "conflicting-row":
				chat.Messages[0].Message.Key.ID = proto.String("18")
			case "no-progress":
				page = demandChunk(0, 20, 20, true)
			case "false-end":
				chat.EndOfHistoryTransferType = hs.Conversation_COMPLETE_AND_NO_MORE_MESSAGE_REMAIN_ON_PRIMARY.Enum()
			case "overflow":
				page = demandChunk(0, 19, 0, true)
			case "newer":
				page = demandChunk(0, 21, 21, true)
			}
			if err := w.accept(ctx, scope, n, page); !errors.Is(err, errEvidence) {
				t.Fatal("accepted invalid evidence", err)
			}
			requireIncomplete(t, w)
			if _, count, oldest, _ := w.Progress(); count != 1 || oldest != "20" {
				t.Fatal("refusal changed cursor")
			}
		})
	}
}

func TestInboxDemandExhaustion(t *testing.T) {
	ctx := t.Context()
	w := pendingDemand(t)
	first := demandChunk(0, 19, 16, true)
	if err := w.accept(ctx, w.scope, demandNotice("first", 0), first); err != nil {
		t.Fatal(err)
	}
	requireIncomplete(t, w)
	if _, err := w.Prepare(&Client{}, "first"); err == nil {
		t.Fatal("reused a request ID")
	}
	req, err := w.Prepare(&Client{}, "second")
	if err != nil {
		t.Fatal(err)
	}
	q := req.GetProtocolMessage().GetPeerDataOperationRequestMessage().GetHistorySyncOnDemandRequest()
	if q.GetOldestMsgID() != "16" || q.GetOnDemandMsgCount() != 15 {
		t.Fatal("incorrect continuation")
	}
	if err = w.accept(ctx, w.scope, demandNotice("first", 0), first); !errors.Is(err, errEvidence) {
		t.Fatal("accepted delayed page")
	}
	last := demandChunk(0, 15, 14, true)
	chat := last.Conversations[0]
	chat.EndOfHistoryTransferType = hs.Conversation_COMPLETE_AND_NO_MORE_MESSAGE_REMAIN_ON_PRIMARY.Enum()
	chat.EndOfHistoryTransfer = proto.Bool(true)
	// A quote spanning two responses overrides the source timestamp order.
	chat.Messages[1].Message.Message = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text: proto.String("child"), ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("16")}}}
	if err = w.accept(ctx, w.scope, demandNotice("second", 0), last); err != nil {
		t.Fatal(err)
	}
	rows, err := w.ordered(ctx)
	if _, _, _, exhausted := w.Progress(); err != nil || !exhausted || len(rows) != 7 || rows[0].ID != "16" || rows[1].ID != "14" {
		t.Fatal("wrong early exhaustion or quote order", err)
	}
}

func TestInboxDemandAnchorDirectionAndTie(t *testing.T) {
	w, err := newDemand(fixtureScope(), 2, demandRow(19))
	if err != nil {
		t.Fatal(err)
	}
	req, err := w.Prepare(&Client{}, "incoming")
	if err != nil {
		t.Fatal(err)
	}
	q := req.GetProtocolMessage().GetPeerDataOperationRequestMessage().GetHistorySyncOnDemandRequest()
	if q.OldestMsgFromMe == nil || q.GetOldestMsgFromMe() || q.GetOnDemandMsgCount() != 1 {
		t.Fatal("lost incoming anchor direction")
	}
	// ID order cannot establish whether another row in the same second was
	// before the cursor. Do not treat the fixture's numeric IDs as timestamps.
	page := demandChunk(0, 18, 18, true)
	page.Conversations[0].Messages[0].Message.MessageTimestamp = proto.Uint64(demandRow(19).GetMessageTimestamp())
	if err = w.accept(t.Context(), w.scope, demandNotice("incoming", 0), page); !errors.Is(err, errEvidence) {
		t.Fatal("accepted ambiguous cursor", err)
	}
	requireIncomplete(t, w)
}

// Reconstruct the redacted shape only. Neither the live markers nor their
// identifiers, phone data or media are fixture inputs.
func TestInboxDemandPeerSession(t *testing.T) {
	for _, tc := range []string{"empty-more", "synthetic-predecessor", "wrong-peer", "local-run", "conflicting-original", "missing-page-index", "missing-first-chunk"} {
		t.Run(tc, func(t *testing.T) {
			ctx := t.Context()
			w, err := newDemand(fixtureScope(), 2, demandRow(20))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = w.Prepare(&Client{}, "peer-request"); err != nil {
				t.Fatal(err)
			}
			notice := &waE2E.HistorySyncNotification{SyncType: waE2E.HistorySyncType_ON_DEMAND.Enum(), PeerDataRequestSessionID: proto.String("peer-request")}
			page := demandChunk(0, 19, 19, true)
			page.Progress = proto.Uint32(100)
			want := errEvidence
			switch tc {
			case "empty-more":
				page.Conversations[0].Messages = nil
				want = errIncomplete
			case "synthetic-predecessor":
				want = nil
			case "wrong-peer":
				notice.PeerDataRequestSessionID = proto.String("previous-request")
			case "local-run":
				notice.PeerDataRequestSessionID = proto.String(w.scope.Run)
			case "conflicting-original":
				notice.OriginalMessageID = proto.String("other-request")
			case "missing-page-index":
				page.ChunkOrder = nil
			case "missing-first-chunk":
				page.ChunkOrder = proto.Uint32(1)
				want = nil
			}
			if err = w.accept(ctx, w.scope, notice, page); !errors.Is(err, want) {
				t.Fatal("unexpected response classification", err)
			}
			if tc == "synthetic-predecessor" {
				rows, err := w.ordered(ctx)
				if err != nil || len(rows) != 2 || rows[0].ID != "19" {
					t.Fatal("matching peer reply was not assembled", err)
				}
				return
			}
			requireIncomplete(t, w)
			if _, count, oldest, exhausted := w.Progress(); exhausted || count != 1 || oldest != "20" {
				t.Fatal("cursor changed or history exhausted")
			}
			if _, err = w.Prepare(&Client{}, "replacement"); err == nil {
				t.Fatal("blind replacement request")
			}
		})
	}
}

// The secondary self-chat returned two rows with a terminal enum but no
// end flag. None of the expected predecessor IDs appeared. Do not infer
// exhaustion from that shape, even with a matching request and 100% progress.
func TestInboxDemandUnconfirmedEnd(t *testing.T) {
	for _, count := range []int{10, 50} {
		w, err := newDemand(fixtureScope(), count+1, demandRow(20))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Prepare(&Client{}, "peer-request"); err != nil {
			t.Fatal(err)
		}
		notice := &waE2E.HistorySyncNotification{SyncType: waE2E.HistorySyncType_ON_DEMAND.Enum(), PeerDataRequestSessionID: proto.String("peer-request")}
		page := demandChunk(0, 2, 1, true)
		page.Progress = proto.Uint32(100)
		page.Conversations[0].EndOfHistoryTransferType = hs.Conversation_COMPLETE_AND_NO_MORE_MESSAGE_REMAIN_ON_PRIMARY.Enum()
		if err = w.accept(t.Context(), w.scope, notice, page); !errors.Is(err, errEvidence) {
			t.Fatalf("count %d: accepted unconfirmed end: %v", count, err)
		}
		requireIncomplete(t, w)
		if _, count, oldest, exhausted := w.Progress(); exhausted || count != 1 || oldest != "20" {
			t.Fatal("unconfirmed end changed the window")
		}
	}
}
