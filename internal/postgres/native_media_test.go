package postgres

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	native "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

type nativePhotoClient struct {
	native.Transport
	data      []byte
	downloads int
}

func (*nativePhotoClient) IsConnected() bool               { return true }
func (*nativePhotoClient) IsLoggedIn() bool                { return true }
func (*nativePhotoClient) SetMediaHTTPClient(*http.Client) {}
func (c *nativePhotoClient) DownloadMediaWithPath(context.Context, string, []byte, []byte, []byte, wm.MediaType, string, bool) ([]byte, error) {
	c.downloads++
	return c.data, nil
}

func TestNativePhotoThroughWorker(t *testing.T) {
	ctx := t.Context()
	key, fp := [32]byte{1}, [32]byte{2}
	f := relayFixtureWithStore(t, testStoreWithKey(t, key), nil, true)
	f.dispatchOptions.NativeStructured = true
	lease, err := f.store.AcquireRuntimeLease(ctx, "fixture-account")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close(ctx)
	if err = lease.BindDevice(ctx, fp); err != nil {
		t.Fatal(err)
	}
	if err = lease.EnableNativeMedia(ctx, fp, key); err != nil {
		t.Fatal(err)
	}
	client := &nativePhotoClient{}
	sender, err := native.NewSender(ctx, "fixture-session", func() error { return nil }, client, lease)
	if err != nil {
		t.Fatal(err)
	}
	source, err := native.NewMediaSource(sender, lease, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	n := nativeFixtureWithSource(t, f, source)
	f.route(t, "123@g.us", -100, 44)
	client.data = n.data
	hash := sha256.Sum256(client.data)
	r := native.Receiver{Store: lease, Session: "fixture-session", Fingerprint: fp, Self: types.NewADJID("12025550999", 0, 2)}
	src := types.MessageSource{Chat: types.NewJID("123", types.GroupServer), Sender: types.NewJID("12025550124", types.DefaultUserServer), IsGroup: true}
	photo := &waE2E.ImageMessage{Caption: proto.String("Native caption"), Mimetype: proto.String("image/png"), DirectPath: proto.String("/private?token=hidden"), FileLength: proto.Uint64(uint64(len(client.data))), MediaKey: bytes.Repeat([]byte{3}, 32), FileSHA256: hash[:], FileEncSHA256: bytes.Repeat([]byte{5}, 32)}
	msg := &events.Message{Info: types.MessageInfo{ID: "photo", Timestamp: time.Now(), MessageSource: src}, Message: &waE2E.Message{ImageMessage: photo}}
	for range 2 {
		if err = r.Admit(ctx, msg); err != nil {
			t.Fatal(err)
		}
	}
	var dedup, payload string
	var sealed []byte
	if err = f.store.pool.QueryRow(ctx, `SELECT j.dedup,j.payload::text,m.sealed FROM jobs j JOIN native_media m ON m.message_id=j.payload->'data'->>'id' WHERE j.kind='wa'`).Scan(&dedup, &payload, &sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(payload, "hidden") || bytes.Contains(sealed, []byte("hidden")) || client.downloads != 0 {
		t.Fatal("unsafe admission")
	}
	if report := f.dispatch(t, dedup, "wa"); report.State != delivery.Done {
		t.Fatal(report)
	}
	// A fresh transport time must neither repeat the download nor allow
	// altered retrieval evidence to replace the original descriptor.
	replay := *msg
	replay.Info.Timestamp = msg.Info.Timestamp.Add(-time.Minute)
	if err := r.Admit(ctx, &replay); err != nil {
		t.Fatal("redelivered photo", err)
	}
	replay.Message = proto.CloneOf(msg.Message)
	replay.Message.ImageMessage.DirectPath = proto.String("/different?token=other")
	if err := r.Admit(ctx, &replay); !errors.Is(err, identity.ErrConflict) {
		t.Fatal("changed descriptor was not rejected", err)
	}
	stored, found, err := lease.NativeMedia(ctx, "fixture-session", "123@g.us", "photo")
	if err != nil || !found || stored.Posted != msg.Info.Timestamp.Unix() || stored.Path != photo.GetDirectPath() {
		t.Fatal("original descriptor changed", err)
	}
	// A second photo arrives under a LID with verified sender-phone evidence.
	msg.Info.ID = "captionless"
	msg.Info.SenderAlt = msg.Info.Sender
	msg.Info.Sender = types.NewJID("12345000000001", types.HiddenUserServer)
	photo.Caption = nil
	if err := r.Admit(ctx, msg); err != nil {
		t.Fatal(err)
	}
	q, err := lease.NativeQuote(ctx, "fixture-session", "123@g.us", "captionless")
	if err != nil || q.Kind != sdk.MsgImage || q.Session != "fixture-session" || q.Body != "" || q.Media == nil || q.Media.Mimetype != "image/png" || q.Sender != "12025550124@c.us" || q.Stanza != "captionless" {
		t.Fatal("captionless image quote", err)
	}
	if _, err := lease.NativeQuote(ctx, "fixture-session", "124@g.us", "captionless"); err != delivery.ErrIncomplete {
		t.Fatal("cross-chat quote", err)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if client.downloads != 1 || len(n.calls) != 1 || n.calls[0].Method != "sendPhoto" || !bytes.Equal(n.calls[0].Body, client.data) || !strings.Contains(n.calls[0].Text, "Native caption") {
		t.Fatal(client.downloads, n.calls)
	}
	mapped, ok, err := f.store.TelegramMapping(ctx, "fixture-account", "master", -100, 2001)
	if err != nil || !ok || mapped.WhatsAppMessage != "photo" || mapped.ThreadID != 44 {
		t.Fatal(mapped, ok, err)
	}
}
