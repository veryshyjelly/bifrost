package whatsmeow

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/veryshyjelly/bifrost/internal/history"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	hs "go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func fixtureScope() demandScope {
	return demandScope{Account: "fixture-account", Session: "session", Run: "run", Chat: types.NewJID("456", types.HiddenUserServer)}
}
func demandRow(i int) *waWeb.WebMessageInfo {
	return &waWeb.WebMessageInfo{Key: &waCommon.MessageKey{RemoteJID: proto.String(fixtureScope().Chat.String()), ID: proto.String(strconv.Itoa(i)), FromMe: proto.Bool(i%2 == 0)},
		MessageTimestamp: proto.Uint64(uint64(1700000000 + i)), Message: &waE2E.Message{Conversation: proto.String("fixture-" + strconv.Itoa(i))}}
}
func demandChunk(index uint32, high, low int, final bool) *hs.HistorySync {
	chat := &hs.Conversation{ID: proto.String(fixtureScope().Chat.String())}
	for i := high; i >= low; i-- {
		chat.Messages = append(chat.Messages, &hs.HistorySyncMsg{Message: demandRow(i)})
	}
	if final {
		chat.EndOfHistoryTransferType = hs.Conversation_COMPLETE_ON_DEMAND_SYNC_BUT_MORE_MSG_REMAIN_ON_PRIMARY.Enum()
	}
	return &hs.HistorySync{SyncType: hs.HistorySync_ON_DEMAND.Enum(), ChunkOrder: proto.Uint32(index), Conversations: []*hs.Conversation{chat}}
}
func demandNotice(id string, order uint32) *waE2E.HistorySyncNotification {
	return &waE2E.HistorySyncNotification{SyncType: waE2E.HistorySyncType_ON_DEMAND.Enum(), OriginalMessageID: proto.String(id), ChunkOrder: proto.Uint32(order)}
}
func requireIncomplete(t *testing.T, w *demandWindow) {
	t.Helper()
	if rows, err := w.ordered(t.Context()); !errors.Is(err, errIncomplete) || rows != nil {
		t.Fatal("partial history published", err)
	}
}

// Count the newest known message exactly once. Exercise actual SDK requests,
// not a mocked OpenWA endpoint. Split each response into overlapping chunks.
func runDemand(t *testing.T, w *demandWindow, c *Client, start int, save func(string, *hs.HistorySync)) {
	t.Helper()
	ctx := t.Context()
	const newest = 3000
	for page := start; page < (w.count-1+49)/50; page++ {
		high := newest - 1 - 50*page
		size := min(50, w.count-1-50*page)
		id := fmt.Sprintf("request-%d", page)
		req, err := w.Prepare(c, id)
		if err != nil {
			t.Fatal(err)
		}
		op := req.GetProtocolMessage().GetPeerDataOperationRequestMessage()
		q := op.GetHistorySyncOnDemandRequest()
		if op.GetPeerDataOperationRequestType() != waE2E.PeerDataOperationRequestType_HISTORY_SYNC_ON_DEMAND || q.GetChatJID() != w.scope.Chat.String() ||
			q.GetOldestMsgID() != strconv.Itoa(high+1) || q.OldestMsgFromMe == nil || q.GetOldestMsgFromMe() != ((high+1)%2 == 0) ||
			q.GetOldestMsgTimestampMS() != int64(1700000000+high+1) || int(q.GetOnDemandMsgCount()) != size {
			t.Fatal("request anchor or count changed", page)
		}
		mid := high - size/2
		last := demandChunk(1, mid, high-size+1, true)
		first := demandChunk(0, high, mid, false)
		for _, chunk := range []*hs.HistorySync{last, last, first} {
			if err := w.accept(ctx, w.scope, demandNotice(id, chunk.GetChunkOrder()), chunk); err != nil {
				t.Fatal(err)
			}
			if chunk == last {
				requireIncomplete(t, w)
			}
			if save != nil {
				save(id, chunk)
			}
		}
	}
	got, err := w.ordered(ctx)
	if err != nil || len(got) != w.count {
		t.Fatal("wrong batch size", len(got), err)
	}
	messages, err := w.Rows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i, row := range got {
		if row.ID != strconv.Itoa(newest-w.count+1+i) || !proto.Equal(messages[row.ID], demandRow(newest-w.count+1+i)) {
			t.Fatal("wrong history row", i)
		}
	}
	if _, err = w.Prepare(c, "extra"); err == nil {
		t.Fatal("requested beyond count")
	}
}

func TestInboxDemandCounts(t *testing.T) {
	for _, arg := range []string{"1", "20", "100", "101", "2000"} {
		t.Run(arg, func(t *testing.T) {
			count, ok := history.Count([]string{arg}, 20)
			if !ok {
				t.Fatal("count")
			}
			w, err := newDemand(fixtureScope(), count, demandRow(3000))
			if err != nil {
				t.Fatal(err)
			}
			runDemand(t, w, &Client{}, 0, nil)
		})
	}
}

// An encrypted, append-only transcript of synthetic responses, not a send
// journal. Replaying it reconstructs the cursor without sending peer requests.
func demandAAD(scope demandScope, seq int, id string) []byte {
	return []byte(fmt.Sprintf("demand-v1/%q/%q/%q/%q/2000/%d/%q", scope.Account, scope.Session, scope.Run, scope.Chat, seq, id))
}
func TestInboxDemandChild(t *testing.T) {
	if os.Getenv("BIFROST_PROBE_CRASH") != "mid_demand" {
		return
	}
	ctx := t.Context()
	c, b := openHistoryInbox(t, os.Getenv("BIFROST_PROBE_DSN"), "one")
	db, err := pgx.Connect(ctx, os.Getenv("BIFROST_PROBE_JOURNAL"))
	if err != nil {
		t.Fatal("open bridge")
	}
	defer db.Close(ctx)
	w, err := newDemand(fixtureScope(), 2000, demandRow(3000))
	if err != nil {
		t.Fatal(err)
	}
	seq := 0
	save := func(id string, obj proto.Message) {
		raw, err := proto.Marshal(obj)
		if err != nil {
			t.Fatal(err)
		}
		sealed := b.aead.Seal(nil, nil, raw, demandAAD(w.scope, seq, id))
		if _, err = db.Exec(ctx, `INSERT INTO demand_log VALUES($1,$2,$3)`, seq, id, sealed); err != nil {
			t.Fatal(err)
		}
		seq++
	}
	save("head", demandRow(3000))
	runDemand(t, w, c, 0, func(id string, chunk *hs.HistorySync) {
		save(id, chunk)
		if id == "request-20" {
			os.Exit(crashExit)
		}
	})
	t.Fatal("missed partial chunk crash")
}
func TestInboxDemandRestart(t *testing.T) {
	ctx := t.Context()
	device, _ := historySchema(t)
	bridge, db := probeSchema(t)
	if _, err := db.Exec(ctx, `CREATE TABLE demand_log(seq int PRIMARY KEY,id text NOT NULL,sealed bytea NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BIFROST_PROBE_JOURNAL", bridge)
	crashProbe(t, "TestInboxDemandChild", device, "mid_demand")
	c, b := openHistoryInbox(t, device, "one")
	scope := fixtureScope()
	rows, err := db.Query(ctx, `SELECT seq,id,sealed FROM demand_log ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var w *demandWindow
	for i := 0; rows.Next(); i++ {
		var seq int
		var id string
		var sealed []byte
		if err := rows.Scan(&seq, &id, &sealed); err != nil || seq != i {
			t.Fatal("missing log record", err)
		}
		raw, err := b.aead.Open(nil, nil, sealed, demandAAD(scope, seq, id))
		if err != nil {
			t.Fatal(err)
		}
		if seq == 0 {
			head := &waWeb.WebMessageInfo{}
			if err = proto.Unmarshal(raw, head); err != nil {
				t.Fatal(err)
			}
			w, err = newDemand(scope, 2000, head)
			if err != nil {
				t.Fatal(err)
			}
			continue
		}
		chunk := &hs.HistorySync{}
		if err = proto.Unmarshal(raw, chunk); err != nil {
			t.Fatal(err)
		}
		if pending, _, _, _ := w.Progress(); pending == "" {
			if _, err = w.Prepare(c, id); err != nil {
				t.Fatal(err)
			}
		}
		if err = w.accept(ctx, scope, demandNotice(id, chunk.GetChunkOrder()), chunk); err != nil {
			t.Fatal(err)
		}
	}
	if w == nil {
		t.Fatal("no window")
	}
	if pending, count, _, _ := w.Progress(); rows.Err() != nil || pending != "request-20" || count != 1001 {
		t.Fatal("restart lost pending request", rows.Err())
	}
	requireIncomplete(t, w)
	if _, err = w.Prepare(c, "replacement"); err == nil {
		t.Fatal("replaced pending request")
	}
	if err = w.accept(ctx, scope, demandNotice("request-20", 0), demandChunk(0, 1999, 1974, false)); err != nil {
		t.Fatal(err)
	}
	runDemand(t, w, c, 21, nil)
}

// The SDK copies the supplied chat verbatim. Equal user digits across
// namespaces do not prove an alias, even with a matching peer session.
func TestInboxDemandIncomingAddress(t *testing.T) {
	lid := fixtureScope().Chat
	pn := types.NewJID(lid.User, types.DefaultUserServer)
	for _, tc := range []struct {
		name        string
		chat, other types.JID
	}{
		{"lid", lid, pn}, {"phone", pn, lid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope := fixtureScope()
			scope.Chat = tc.chat
			head := demandRow(11)
			head.Key.RemoteJID = proto.String(tc.chat.String())
			for _, target := range []types.JID{tc.chat, tc.other} {
				w, err := newDemand(scope, 2, head)
				if err != nil {
					t.Fatal(err)
				}
				req, err := w.Prepare(&Client{}, "peer")
				if err != nil {
					t.Fatal(err)
				}
				q := req.GetProtocolMessage().GetPeerDataOperationRequestMessage().GetHistorySyncOnDemandRequest()
				if q.GetChatJID() != tc.chat.String() || q.GetOldestMsgID() != "11" || q.OldestMsgFromMe == nil || q.GetOldestMsgFromMe() || q.GetOldestMsgTimestampMS() != 1700000011 || q.GetOnDemandMsgCount() != 1 {
					t.Fatal("incoming anchor changed")
				}
				n := &waE2E.HistorySyncNotification{SyncType: waE2E.HistorySyncType_ON_DEMAND.Enum(), PeerDataRequestSessionID: proto.String("peer")}
				page := demandChunk(0, 10, 10, true)
				chat := page.Conversations[0]
				chat.ID = proto.String(target.String())
				chat.Messages[0].Message.Key.RemoteJID = proto.String(target.String())
				err = w.accept(t.Context(), scope, n, page)
				if target == tc.chat {
					if err != nil || !w.Ready() {
						t.Fatal("matching page not accepted", err)
					}
					continue
				}
				if _, count, oldest, _ := w.Progress(); !errors.Is(err, errEvidence) || oldest != "11" || count != 1 {
					t.Fatal("unverified address changed history", err)
				}
				requireIncomplete(t, w)
			}
		})
	}
}
