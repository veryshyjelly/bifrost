package demand

import (
	"errors"
	"strconv"
	"testing"

	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	hs "go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func TestKnownPredecessors(t *testing.T) {
	scope := Scope{Account: "fixture", Session: "session", Run: "run", Chat: types.NewJID("456", types.HiddenUserServer)}
	row := func(i int) *waWeb.WebMessageInfo {
		return &waWeb.WebMessageInfo{Key: &waCommon.MessageKey{RemoteJID: proto.String(scope.Chat.String()), ID: proto.String(strconv.Itoa(i)), FromMe: proto.Bool(false)}, MessageTimestamp: proto.Uint64(uint64(i)), Message: &waE2E.Message{Conversation: proto.String("text")}}
	}
	receive := func(t *testing.T, w *Window, id string, end bool, rows ...*waWeb.WebMessageInfo) error {
		t.Helper()
		if _, err := w.Prepare(&wm.Client{}, id); err != nil {
			t.Fatal(err)
		}
		n := &waE2E.HistorySyncNotification{SyncType: waE2E.HistorySyncType_ON_DEMAND.Enum(), PeerDataRequestSessionID: &id}
		chat := &hs.Conversation{ID: proto.String(scope.Chat.String()), EndOfHistoryTransferType: hs.Conversation_COMPLETE_ON_DEMAND_SYNC_BUT_MORE_MSG_REMAIN_ON_PRIMARY.Enum()}
		if end {
			chat.EndOfHistoryTransfer = proto.Bool(true)
			chat.EndOfHistoryTransferType = hs.Conversation_COMPLETE_AND_NO_MORE_MESSAGE_REMAIN_ON_PRIMARY.Enum()
		}
		for _, r := range rows {
			chat.Messages = append(chat.Messages, &hs.HistorySyncMsg{Message: r})
		}
		page := &hs.HistorySync{SyncType: hs.HistorySync_ON_DEMAND.Enum(), ChunkOrder: proto.Uint32(0), Progress: proto.Uint32(100), Conversations: []*hs.Conversation{chat}}
		return w.Accept(t.Context(), scope, n, page)
	}
	newWindow := func(t *testing.T) *Window {
		t.Helper()
		known := []*waWeb.WebMessageInfo{row(99), row(90)}
		w, err := New(scope, 4, row(100), known)
		if err != nil {
			t.Fatal(err)
		}
		known[0].Message.Conversation = proto.String("changed")
		return w
	}
	conflict := row(99)
	conflict.Message.Conversation = proto.String("changed")
	for _, tc := range []struct {
		name string
		end  bool
		rows []*waWeb.WebMessageInfo
		want error
	}{
		{"older only", false, []*waWeb.WebMessageInfo{row(89), row(88), row(87)}, ErrIncomplete},
		{"early exhaustion", true, []*waWeb.WebMessageInfo{row(99)}, ErrIncomplete},
		{"conflict", false, []*waWeb.WebMessageInfo{conflict}, ErrEvidence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWindow(t)
			if err := receive(t, w, "first", tc.end, tc.rows...); !errors.Is(err, tc.want) {
				t.Fatal(err)
			}
			if pending, count, oldest, end := w.Progress(); pending != "first" || count != 1 || oldest != "100" || end {
				t.Fatal("disputed cursor advanced")
			}
			if _, err := w.Prepare(&wm.Client{}, "replacement"); err == nil {
				t.Fatal("replacement accepted")
			}
			if rows, err := w.Rows(t.Context()); rows != nil || !errors.Is(err, ErrIncomplete) {
				t.Fatal("partial batch")
			}
		})
	}
	w := newWindow(t)
	if err := receive(t, w, "first", false, row(99), row(98)); err != nil || w.Ready() {
		t.Fatal("unexpected first page", err)
	}
	if err := receive(t, w, "second", false, row(90)); err != nil {
		t.Fatal(err)
	}
	rows, err := w.Rows(t.Context())
	if err != nil || len(rows) != 4 {
		t.Fatal(err)
	}
	rows["99"].Message = nil
	again, err := w.Rows(t.Context())
	if err != nil || !proto.Equal(again["99"], row(99)) {
		t.Fatal("result mutated collector")
	}
}
