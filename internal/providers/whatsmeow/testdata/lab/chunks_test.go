package main

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	hs "go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func TestHistoryWindow(t *testing.T) {
	var a anchors
	codes := [3]string{"private-a", "private-b", "private-c"}
	chat := types.NewJID("123456789", types.HiddenUserServer)
	for i := range a {
		a[i] = types.MessageInfo{ID: "private-" + fmt.Sprint(i), Timestamp: time.Unix(100+int64(i), 0), MessageSource: types.MessageSource{Chat: chat}}
	}
	chunk := func(index uint32, rows ...int) *waE2E.HistorySyncNotification {
		conv := &hs.Conversation{ID: proto.String(chat.String())}
		for _, i := range rows {
			body := "private-unrelated"
			if i >= 0 && i < len(codes) {
				body = codes[i]
			}
			row := &waWeb.WebMessageInfo{Key: &waCommon.MessageKey{ID: proto.String(fmt.Sprintf("private-%d", i)), FromMe: proto.Bool(false)}, MessageTimestamp: proto.Uint64(uint64(100 + i)), Message: &waE2E.Message{Conversation: proto.String(body)}}
			conv.Messages = append(conv.Messages, &hs.HistorySyncMsg{Message: row})
		}
		conv.EndOfHistoryTransferType = hs.Conversation_COMPLETE_BUT_MORE_MESSAGES_REMAIN_ON_PRIMARY.Enum()
		page := &hs.HistorySync{SyncType: hs.HistorySync_ON_DEMAND.Enum(), ChunkOrder: &index, Progress: proto.Uint32(100), Conversations: []*hs.Conversation{conv}}
		raw, err := proto.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		w := zlib.NewWriter(&buf)
		w.Write(raw)
		w.Close()
		return &waE2E.HistorySyncNotification{SyncType: waE2E.HistorySyncType_ON_DEMAND.Enum(), PeerDataRequestSessionID: proto.String("expected"), InitialHistBootstrapInlinePayload: buf.Bytes()}
	}
	first := chunk(0, 1, -1)
	last := chunk(1, 0, -1, 2, 3, -100)
	codes[0] = "private-conflict"
	conflict := chunk(2, 0)
	codes[0] = "private-a"
	older := make([]int, 41)
	for i := range older {
		older[i] = -1 - i
	}
	type notice = *waE2E.HistorySyncNotification
	// Successful catch-up does not establish that a subsequent phone page
	// contains the same predecessors.
	offlinePage := chunk(0, older[:35]...)
	t.Run("offline older only", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			l := listener{codes: codes, marks: make(chan marker, 3), pages: make(chan notice, 1), offline: &offlineSync{done: make(chan struct{})}}
			for i, info := range a {
				l.marks <- marker{i, info}
			}
			l.offline.complete()
			caught, status := l.collectMarkers(t.Context(), &bytes.Buffer{})
			if status != "" {
				t.Fatal(status)
			}
			f := &fakePeer{Client: &whatsmeow.Client{}}
			time.AfterFunc(4*time.Second, func() { l.pages <- offlinePage })
			var out bytes.Buffer
			got := l.request(t.Context(), caught, f, func() bool { return true }, &out)
			if got != "predecessors-unverified" || f.sends != 1 || !strings.Contains(out.String(), "before_first=35 marker_window=0 anchor_second=0 newer=0 undated=0") {
				t.Fatal("unexpected post-catch-up history result", got)
			}
		})
	})
	// The delayed direct-chat probe returned only older rows after five minutes.
	delayedPage := chunk(0, older[:38]...)
	t.Run("delayed older only", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			l := listener{delayed: true, codes: codes, pages: make(chan notice, 1)}
			f := &fakePeer{Client: &whatsmeow.Client{}}
			start := time.Now()
			time.AfterFunc(5*time.Minute+3*time.Second, func() { l.pages <- delayedPage })
			var out bytes.Buffer
			got := l.request(t.Context(), a, f, func() bool { return true }, &out)
			if got != "predecessors-unverified" || f.sends != 1 || time.Since(start) != 8*time.Minute || !strings.Contains(out.String(), "before_first=38 marker_window=0 anchor_second=0 newer=0 undated=0") {
				t.Fatal("unexpected delayed history result", got)
			}
		})
	})
	for _, tc := range []struct {
		name, want string
		pages      []notice
	}{
		{"delayed overlap", "page-inspected", []notice{last, last, first}},
		{"older only", "predecessors-unverified", []notice{chunk(0, older...)}},
		{"missing zero", "chunk-gap", []notice{chunk(1, 0, 1)}},
		{"lost middle", "chunk-gap", []notice{first, chunk(2, 0)}},
		{"index collision", "chunk-conflict", []notice{first, last, chunk(0, 0)}},
		{"changed row", "row-conflict", []notice{first, last, conflict}},
		{"invalid index", "invalid-chunk", []notice{chunk(maxReplies, 0, 1)}},
		{"no response", "timeout-incomplete", nil},
		{"duplicate flood", "reply-limit", []notice{first, first, first, first, first, first, first, first, first}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l := listener{codes: codes, pages: make(chan notice, maxReplies)}
				f := &fakePeer{Client: &whatsmeow.Client{}}
				go func() {
					for _, n := range tc.pages {
						time.Sleep(10 * time.Second)
						l.pages <- n
					}
				}()
				var out bytes.Buffer
				start := time.Now()
				got := l.request(context.Background(), a, f, func() bool { return true }, &out)
				if got != tc.want || f.sends != 1 || f.downloads != 0 || l.active.Load() {
					t.Fatal(got, f.sends, f.downloads)
				}
				if strings.Contains(out.String(), "private") || strings.Contains(out.String(), chat.User) {
					t.Fatal("unredacted report")
				}
				if tc.name == "older only" && (time.Since(start) != 3*time.Minute || !strings.Contains(out.String(), "before_first=41 marker_window=0 anchor_second=0 newer=0 undated=0")) {
					t.Fatal("older rows mistaken for recent history")
				}
				if got == "page-inspected" && (time.Since(start) != 3*time.Minute || !strings.Contains(out.String(), "unique_rows=6 duplicate_chunks=1 overlap=1 gaps=0 before_first=1 marker_window=2 anchor_second=1 newer=1 undated=1")) {
					t.Fatal("unexpected aggregate")
				}
			})
		})
	}
}

func TestDelayedHistory(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		sends      int
		elapsed    time.Duration
	}{
		{"full window", "timeout-incomplete", 1, 8 * time.Minute},
		{"canceled", "stopped-before-request", 0, time.Minute},
		{"lost ownership", "preflight-failed", 0, 5 * time.Minute},
		{"late markers", "insufficient-session-time", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				budget := 15 * time.Minute
				if tc.name == "late markers" {
					budget = 8 * time.Minute
				}
				ctx, cancel := context.WithTimeout(t.Context(), budget)
				defer cancel()
				if tc.name == "canceled" {
					time.AfterFunc(time.Minute, cancel)
				}
				start := time.Now()
				l := listener{delayed: true}
				f := &fakePeer{Client: &whatsmeow.Client{}}
				var a anchors
				a[2] = types.MessageInfo{ID: "third", Timestamp: start, MessageSource: types.MessageSource{Chat: types.NewJID("123", types.HiddenUserServer)}}
				valid := func() bool { return tc.name != "lost ownership" || time.Since(start) < 5*time.Minute }
				got := l.request(ctx, a, f, valid, &bytes.Buffer{})
				if got != tc.want || f.sends != tc.sends || time.Since(start) != tc.elapsed || l.active.Load() {
					t.Fatal(got, f.sends, time.Since(start))
				}
			})
		})
	}
}
