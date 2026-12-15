package main

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/rand"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	hs "go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestAuthorization(t *testing.T) {
	for _, tc := range []struct {
		mode, line string
		want       bool
	}{
		{"listen-secondary", "CONNECT SECONDARY\n", false}, {"listen-secondary", "LISTEN SECONDARY INBOX\n", true},
		{"history-delayed", "REQUEST ONE DELAYED SECONDARY HISTORY PAGE\n", true},
		{"history-delayed", "REQUEST ONE SECONDARY HISTORY PAGE\n", false},
		{"history", "REQUEST ONE DELAYED SECONDARY HISTORY PAGE\n", false},
		{"check", "", true}, {"observe", "CONNECT SECONDARY\n", true}, {"history", "REQUEST ONE SECONDARY HISTORY PAGE\n", true}, {"history", "CONNECT SECONDARY\n", false}, {"observe", "", false}, {"history", "yes\n", false}, {"send", "yes\n", false},
	} {
		if authorized(tc.mode, strings.NewReader(tc.line), io.Discard) != tc.want {
			t.Fatal(tc.mode)
		}
	}
}

func TestSocketBoundary(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "wmlab-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(dir)
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if localConfig(real) != nil || localConfig("postgres://localhost") != nil {
		t.Fatal("accepted non-socket")
	}
	s, err := net.Listen("unix", filepath.Join(real, ".s.PGSQL.5432"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "PG") {
			name, _, _ := strings.Cut(kv, "=")
			t.Setenv(name, "")
			os.Unsetenv(name)
		}
	}
	cfg := localConfig(real)
	if cfg == nil || cfg.User != "device" || cfg.Database != "lifecycle" || cfg.Host != real || len(cfg.Fallbacks) != 0 {
		t.Fatal("invalid socket configuration")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err = os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if localConfig(link) != nil {
		t.Fatal("accepted symlink")
	}
	t.Setenv("PGHOST", "localhost")
	if localConfig(real) != nil {
		t.Fatal("accepted environment override")
	}
}

func TestExclusiveDevice(t *testing.T) {
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("bad test configuration")
	}
	ctx := t.Context()
	admin := stdlib.OpenDB(*cfg)
	defer admin.Close()
	schema := "lab_" + strings.ToLower(rand.Text())
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err = admin.ExecContext(ctx, "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	defer admin.ExecContext(ctx, "DROP SCHEMA "+quoted+" CASCADE")
	cfg.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	other := stdlib.OpenDB(*cfg)
	defer other.Close()
	denied := func(context.Context, *store.Device, func() bool) string { t.Fatal("unexpected start"); return "" }
	if withDevice(ctx, db, denied) != "schema-mismatch" {
		t.Fatal("empty schema accepted")
	}
	s := sqlstore.NewWithDB(db, "postgres", nil)
	if err = s.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	if withDevice(ctx, db, denied) != "expected-one-device" {
		t.Fatal("empty store accepted")
	}
	d := s.NewDevice()
	id := types.NewADJID("12025550123", 0, 1)
	d.ID = &id
	d.Account = &waAdv.ADVSignedDeviceIdentity{Details: []byte("test"), AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64)}
	if err = d.Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "CREATE TABLE probe (id boolean primary key, fingerprint bytea); INSERT INTO probe VALUES(true,'bad')"); err != nil {
		t.Fatal(err)
	}
	if withDevice(ctx, db, denied) != "identity-mismatch" {
		t.Fatal("mismatch accepted")
	}
	if _, err = db.ExecContext(ctx, "UPDATE probe SET fingerprint=$1", fingerprint(d)); err != nil {
		t.Fatal(err)
	}
	result := withDevice(ctx, db, func(ctx context.Context, dev *store.Device, valid func() bool) string {
		if !valid() || dev.GetJID() != id || withDevice(ctx, other, denied) != "busy-or-unavailable" {
			t.Fatal("exclusive session missing")
		}
		if _, err = other.ExecContext(ctx, "UPDATE probe SET fingerprint='bad'"); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(6 * time.Second):
			t.Fatal("identity change did not stop session")
		}
		return "stopped"
	})
	if result != "stopped" || withDevice(ctx, other, denied) != "identity-mismatch" {
		t.Fatal("lease not released", result)
	}
}

func TestMarkersAndNotificationScope(t *testing.T) {
	own := types.NewJID("567", types.HiddenUserServer)
	peer := types.NewJID("123", types.HiddenUserServer)
	l := listener{own: own, marks: make(chan marker, 4), pages: make(chan *waE2E.HistorySyncNotification, 1), codes: [3]string{"a", "b", "c"}}
	event := &events.Message{Info: types.MessageInfo{ID: "id", Timestamp: time.Now(), MessageSource: types.MessageSource{Chat: peer, Sender: peer}}, Message: &waE2E.Message{Conversation: proto.String("a")}}
	event.IsViewOnce = true
	l.message(event)
	event.IsViewOnce = false
	event.Info.IsFromMe = true
	l.message(event)
	event.Info.IsFromMe = false
	l.message(event)
	if len(l.marks) != 1 {
		t.Fatal("invalid marker filter")
	}
	m := <-l.marks
	var a anchors
	if !a.add(m) || a.add(m) {
		t.Fatal("duplicate")
	}
	m.index = 1
	m.info.ID = "new"
	m.info.Timestamp = m.info.Timestamp.Add(time.Second)
	m.info.Chat = own
	if a.add(m) {
		t.Fatal("mixed chats")
	}
	n := &waE2E.HistorySyncNotification{SyncType: waE2E.HistorySyncType_ON_DEMAND.Enum(), PeerDataRequestSessionID: proto.String("request")}
	event.Message = &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{HistorySyncNotification: n}}
	l.active.Store(true)
	l.message(event)
	event.Info.IsFromMe = true
	event.Info.Sender = own
	l.message(event)
	if len(l.pages) != 1 || l.stats.rejected.Load() != 1 || !matches(<-l.pages, "request") {
		t.Fatal("wrong notification scope")
	}
	n.OriginalMessageID = proto.String("other")
	if matches(n, "request") {
		t.Fatal("conflicting identifiers")
	}
}

func TestRedactedPage(t *testing.T) {
	chat := types.NewJID("123456789", types.HiddenUserServer)
	codes := [3]string{"private-one", "private-two", "private-three"}
	var a anchors
	conv := &hs.Conversation{ID: proto.String(chat.String())}
	p := &hs.HistorySync{SyncType: hs.HistorySync_ON_DEMAND.Enum(), ChunkOrder: proto.Uint32(0), Conversations: []*hs.Conversation{conv}}
	for i := range a {
		a[i] = types.MessageInfo{ID: "secret-" + codes[i], Timestamp: time.Unix(100+int64(i), 0), MessageSource: types.MessageSource{Chat: chat}}
		if i < 2 {
			conv.Messages = append(conv.Messages, &hs.HistorySyncMsg{Message: &waWeb.WebMessageInfo{MessageTimestamp: proto.Uint64(uint64(a[i].Timestamp.Unix())), Key: &waCommon.MessageKey{ID: &a[i].ID, FromMe: proto.Bool(false)}, Message: &waE2E.Message{Conversation: &codes[i]}}})
		}
	}
	probe := func(want string) {
		t.Helper()
		raw, err := proto.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		var buf, out bytes.Buffer
		w := zlib.NewWriter(&buf)
		w.Write(raw)
		w.Close()
		var batch observation
		got := batch.add(&waE2E.HistorySyncNotification{}, buf.Bytes(), a, codes, &out)
		if got == "" {
			got = batch.report(&out)
		}
		if got != want || strings.Contains(out.String(), "private") || strings.Contains(out.String(), chat.User) {
			t.Fatal("unexpected report", got)
		}
	}
	probe("page-inspected")
	conv.Messages[0].Message.Key.ID = proto.String("unrelated")
	probe("predecessors-unverified")
	// Observed direct-chat shape. Progress is not predecessor evidence.
	p.Progress = proto.Uint32(100)
	conv.EndOfHistoryTransferType = hs.Conversation_COMPLETE_BUT_MORE_MESSAGES_REMAIN_ON_PRIMARY.Enum()
	conv.Messages = nil
	for i := range 44 {
		conv.Messages = append(conv.Messages, &hs.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
			MessageTimestamp: proto.Uint64(uint64(i + 1)), Key: &waCommon.MessageKey{ID: proto.String(strconv.Itoa(i)), FromMe: proto.Bool(false)}, Message: &waE2E.Message{Conversation: proto.String("private-unrelated")},
		}})
	}
	probe("predecessors-unverified")
	conv.Messages = nil
	probe("predecessors-unverified")
	conv.ID = proto.String("other")
	probe("unexpected-conversation")
}

// Use the real request builder but no transport or credentials.
type fakePeer struct {
	*whatsmeow.Client
	sends, downloads int
	fail             bool
}

func (f *fakePeer) SendPeerMessage(_ context.Context, _ *waE2E.Message) (whatsmeow.SendResponse, error) {
	f.sends++
	if f.fail {
		return whatsmeow.SendResponse{}, context.DeadlineExceeded
	}
	return whatsmeow.SendResponse{ID: "expected"}, nil
}
func (f *fakePeer) Download(context.Context, whatsmeow.DownloadableMessage) ([]byte, error) {
	f.downloads++
	return nil, io.EOF
}

func TestSingleRequest(t *testing.T) {
	for _, tc := range []struct {
		want        string
		valid, fail bool
		sends       int
	}{
		{"preflight-failed", false, false, 0}, {"unconfirmed-no-retry", true, true, 1}, {"invalid-media-evidence", true, false, 1},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		f := &fakePeer{Client: &whatsmeow.Client{}, fail: tc.fail}
		l := listener{pages: make(chan *waE2E.HistorySyncNotification, 2)}
		n := &waE2E.HistorySyncNotification{SyncType: waE2E.HistorySyncType_ON_DEMAND.Enum(), PeerDataRequestSessionID: proto.String("not-ours"), FileLength: proto.Uint64(1), MediaKey: make([]byte, 32), FileSHA256: make([]byte, 32), FileEncSHA256: bytes.Repeat([]byte{1}, 32)}
		l.pages <- n
		l.pages <- &waE2E.HistorySyncNotification{SyncType: n.SyncType, PeerDataRequestSessionID: proto.String("expected")}
		var a anchors
		a[2] = types.MessageInfo{ID: "marker", Timestamp: time.Now(), MessageSource: types.MessageSource{Chat: types.NewJID("123", types.HiddenUserServer)}}
		got := l.request(ctx, a, f, func() bool { return tc.valid }, io.Discard)
		cancel()
		if got != tc.want || f.sends != tc.sends || f.downloads != 0 || l.active.Load() {
			t.Fatal(got, f.sends, f.downloads)
		}
	}
}
