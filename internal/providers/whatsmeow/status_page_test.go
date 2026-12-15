package whatsmeow

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	hs "go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

type statusSink struct {
	Admission
	posts []identity.NativeUpdate
}

func (s *statusSink) AdmitNativeUpdate(_ context.Context, _ [32]byte, _ string, u identity.NativeUpdate) (bool, error) {
	s.posts = append(s.posts, u)
	return true, nil
}
func statusPayload(t *testing.T, p *hs.HistorySync) []byte {
	t.Helper()
	raw, err := proto.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	if _, err = w.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func TestStatusPageScope(t *testing.T) {
	sink := &statusSink{}
	self := types.NewADJID("12025550999", 0, 2)
	r := Receiver{Store: sink, Session: "session", Fingerprint: [32]byte{1}, Self: self}
	row := &waWeb.WebMessageInfo{Key: &waCommon.MessageKey{FromMe: proto.Bool(false), ID: proto.String("one"), RemoteJID: proto.String("status@broadcast"), Participant: proto.String("12345000000001@lid")}, MessageTimestamp: proto.Uint64(1700000000), Message: &waE2E.Message{Conversation: proto.String("hello")}}
	page := &hs.HistorySync{SyncType: hs.HistorySync_INITIAL_STATUS_V3.Enum(), StatusV3Messages: []*waWeb.WebMessageInfo{row}}
	n := &waE2E.HistorySyncNotification{SyncType: waE2E.HistorySyncType_INITIAL_STATUS_V3.Enum()}
	msg := &events.Message{Info: types.MessageInfo{ID: "sync", Category: "peer", MessageSource: types.MessageSource{IsFromMe: true, Chat: self.ToNonAD(), Sender: self.ToNonAD()}}, Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_HISTORY_SYNC_NOTIFICATION.Enum(), HistorySyncNotification: n}}}
	msg.RawMessage = msg.Message
	reject := func() {
		t.Helper()
		if r.Admit(t.Context(), msg) == nil || len(sink.posts) != 0 {
			t.Fatal("accepted invalid page")
		}
	}
	n.InitialHistBootstrapInlinePayload = statusPayload(t, page)
	msg.Info.IsFromMe = false
	reject()
	msg.Info.IsFromMe = true
	n.ChunkOrder = proto.Uint32(1)
	reject()
	n.ChunkOrder = nil
	n.InitialHistBootstrapInlinePayload = append(n.InitialHistBootstrapInlinePayload, 0)
	reject()
	row.Participant = proto.String("12025550123@s.whatsapp.net")
	n.InitialHistBootstrapInlinePayload = statusPayload(t, page)
	reject()
	row.Participant = nil
	row.Key.RemoteJID = proto.String("12025550123@s.whatsapp.net")
	n.InitialHistBootstrapInlinePayload = statusPayload(t, page)
	reject()
	row.Key.RemoteJID = proto.String("status@broadcast")
	row.Message.Conversation = proto.String(string(bytes.Repeat([]byte{'x'}, maxStatusPage)))
	n.InitialHistBootstrapInlinePayload = statusPayload(t, page)
	reject()
	row.Message.Conversation = proto.String("hello")
	bad := proto.CloneOf(row)
	page.StatusV3Messages = append(page.StatusV3Messages, bad)
	bad.Key.Participant = proto.String("12025550123@s.whatsapp.net")
	n.InitialHistBootstrapInlinePayload = statusPayload(t, page)
	reject()
	bad.Key.Participant = row.Key.Participant
	bad.Message.Conversation = proto.String("conflict")
	n.InitialHistBootstrapInlinePayload = statusPayload(t, page)
	reject()
	bad.Key.ID = proto.String("two")
	bad.Message.Conversation = proto.String("")
	n.InitialHistBootstrapInlinePayload = statusPayload(t, page)
	reject()
	bad.Message.Conversation = proto.String("valid")
	bad.Key.FromMe = nil
	n.InitialHistBootstrapInlinePayload = statusPayload(t, page)
	reject()
	page.StatusV3Messages[1] = proto.CloneOf(row)
	n.InitialHistBootstrapInlinePayload = statusPayload(t, page)
	msg.Info.Sender = self
	reject()
	msg.Info.Sender = self.ToNonAD()
	msg.Info.Category = ""
	reject()
	msg.Info.Category = "peer"
	n.InitialHistBootstrapInlinePayload = statusPayload(t, page)
	if err := r.Admit(t.Context(), msg); err != nil || len(sink.posts) != 1 || sink.posts[0].Sender != "12345000000001@lid" || sink.posts[0].SenderPhone != "" || sink.posts[0].Timestamp != 1700000000 {
		t.Fatal(err, sink.posts)
	}
}

type statusDownload struct {
	downloader
	data []byte
}

func (s statusDownload) DownloadMediaWithPath(ctx context.Context, path string, enc, plain, key []byte, kind wm.MediaType, mms string, noHash bool) ([]byte, error) {
	if kind != wm.MediaHistory || path != "/sync?auth=test" || noHash || mms != "" || ctx.Value(wireLimit{}) != int64(len(s.data)) || enc[0] != 1 || key[0] != 2 {
		return nil, delivery.ErrInvalid
	}
	return s.data, nil
}
func TestStatusDownloadIntegrity(t *testing.T) {
	data := []byte("test")
	hash := sha256.Sum256(data)
	r := Receiver{media: &MediaSource{client: statusDownload{data: data}, limit: 4}}
	n := &waE2E.HistorySyncNotification{FileLength: proto.Uint64(4), DirectPath: proto.String("/sync?auth=test"), MediaKey: bytes.Repeat([]byte{2}, 32), FileSHA256: hash[:], FileEncSHA256: bytes.Repeat([]byte{1}, 32)}
	if b, err := r.statusBytes(t.Context(), n); err != nil || !bytes.Equal(data, b) {
		t.Fatal(err)
	}
	hash[0] ^= 1
	if _, err := r.statusBytes(t.Context(), n); !errors.Is(err, delivery.ErrInvalid) {
		t.Fatal(err)
	}
}

func TestStatusRecordAllocationLimit(t *testing.T) {
	mapping := []byte{0x7a, 0}
	if !boundedStatusRecords(mapping) || boundedStatusRecords(bytes.Repeat(mapping, 4097)) {
		t.Fatal("mapping limit")
	}
	row := []byte{0x1a, 0}
	if !boundedStatusRecords(bytes.Repeat(row, 4096)) || boundedStatusRecords(bytes.Repeat(row, 4097)) || boundedStatusRecords([]byte{0x12, 0}) || boundedStatusRecords([]byte{0x1a}) {
		t.Fatal("invalid Status page bounds")
	}
}
