package whatsmeow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/attachments"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/providers"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

type downloadFixture struct {
	fakeTransport
	http    *http.Client
	media   identity.NativeMedia
	data    []byte
	failure error
	calls   int
}

func (f *downloadFixture) SetMediaHTTPClient(c *http.Client) { f.http = c }
func (f *downloadFixture) NativeMedia(_ context.Context, session, chat, id string) (identity.NativeMedia, bool, error) {
	return f.media, session == "session" && (chat == packetChat || chat == "status@broadcast") && id == "photo", nil
}
func (f *downloadFixture) DownloadMediaWithPath(ctx context.Context, path string, enc, plain, key []byte, kind wm.MediaType, mms string, noHash bool) ([]byte, error) {
	f.calls++
	if path != f.media.Path || !bytes.Equal(enc, f.media.CipherHash) || !bytes.Equal(plain, f.media.PlainHash) || !bytes.Equal(key, f.media.Key) || kind != wm.MediaImage || noHash || mms != "" || ctx.Value(wireLimit{}) != int64(3) {
		return nil, delivery.ErrInvalid
	}
	return f.data, f.failure
}

type fixtureWire int

func (n fixtureWire) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(make([]byte, n)))}, nil
}
func TestMediaWireBound(t *testing.T) {
	for _, size := range []int{26, 27} {
		req, _ := http.NewRequestWithContext(context.WithValue(t.Context(), wireLimit{}, int64(3)), "GET", "https://example.invalid", nil)
		resp, err := (mediaTransport{fixtureWire(size), 1024}).RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		var overflow *http.MaxBytesError
		if len(got) != 26 || (size == 26 && err != nil) || (size == 27 && !errors.As(err, &overflow)) {
			t.Fatal(size, len(got), err)
		}
	}
}
func TestNativeDownload(t *testing.T) {
	ctx := t.Context()
	digest := sha256.Sum256([]byte("abc"))
	f := &downloadFixture{data: []byte("abc"), media: identity.NativeMedia{Sender: packetChat, Posted: time.Now().Unix(), Kind: sdk.MsgImage, Metadata: sdk.ChatHistoryMedia{Mimetype: "image/jpeg", SizeBytes: 3}, Path: "/private?x=1", Key: make([]byte, 32), PlainHash: digest[:], CipherHash: bytes.Repeat([]byte{1}, 32)}}
	sender, err := NewSender(ctx, "session", func() error { return nil }, f, f)
	if err != nil {
		t.Fatal(err)
	}
	source, err := NewMediaSource(sender, f, 1024)
	if err != nil || f.http == nil || f.http.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
		t.Fatal(err)
	}
	assets, err := attachments.NewAssets(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sources, err := attachments.NewSources(assets, source, func(context.Context, string, string) (attachments.Telegram, error) {
		panic("unexpected telegram lookup")
	}, "session", t.TempDir(), 1024)
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"", "photo"} {
		asset, err := sources.WhatsApp(ctx, sdk.ChatHistoryMessage{ChatID: packetChat, ID: "photo", Type: sdk.MsgImage}, status)
		if err != nil || asset.Hash != fmt.Sprintf("%x", digest) || asset.MIME != "image/jpeg" {
			t.Fatal(asset, err)
		}
	}
	f.media.Posted -= 86400
	if _, err = source.StoredStatusMedia(ctx, "session", "photo", 1024); err == nil {
		t.Fatal("expired status")
	}
	for _, tc := range []struct {
		session, id string
		max         int64
	}{{"other", "photo", 1024}, {"session", "unknown", 1024}, {"session", "photo", 2}} {
		if _, err = source.SourceMedia(ctx, tc.session, packetChat, tc.id, tc.max); err == nil {
			t.Fatal(tc)
		}
	}
	if f.calls != 2 {
		t.Fatal("unexpected download")
	}
	for _, data := range []string{"abcx", "ab", "abd"} {
		f.data = []byte(data)
		if out, err := source.SourceMedia(ctx, "session", packetChat, "photo", 1024); out != nil || err != delivery.ErrLocalRetry {
			t.Fatal("bad plaintext", err)
		}
	}
	f.data = []byte("abc")
	f.failure = wm.ErrMediaDownloadFailedWith410
	_, err = source.SourceMedia(ctx, "session", packetChat, "photo", 1024)
	var refusal *providers.Error
	if !errors.As(err, &refusal) || refusal.Code != "MEDIA_SOURCE_UNAVAILABLE" {
		t.Fatal(err)
	}
}
func TestIncomingAttachments(t *testing.T) {
	self := types.NewJID("12025550999", types.DefaultUserServer)
	peer := types.NewJID("12025550123", types.DefaultUserServer)
	info := types.MessageInfo{ID: "incoming", Timestamp: time.Now(), MessageSource: types.MessageSource{Chat: peer, Sender: peer}}
	upload := wm.UploadResponse{URL: "http://sender.invalid", DirectPath: "/protected?x=1", FileLength: 3, MediaKey: make([]byte, 32), FileSHA256: make([]byte, 32), FileEncSHA256: make([]byte, 32)}
	ci := &waE2E.ContextInfo{StanzaID: proto.String("quote"), Participant: proto.String(peer.String()), MentionedJID: []string{peer.String()}}
	for _, tc := range []struct {
		kind string
		want sdk.MessageType
	}{{"photo", sdk.MsgImage}, {"video", sdk.MsgVideo}, {"audio", sdk.MsgAudio}, {"audio", sdk.MsgVoice}, {"document", sdk.MsgDocument}, {"sticker", sdk.MsgSticker}} {
		m := mediaPacket(tc.kind, sdk.SendMediaRequest{Mimetype: "application/octet-stream", Filename: "example.pdf", Caption: "caption"}, ci, upload, tc.want == sdk.MsgVoice, false)
		e := &events.Message{Info: info, Message: m}
		n, media, err := incomingMedia(e, self, types.EmptyJID)
		if err != nil || media.Kind != tc.want || n.Quote != "quote" || len(n.Mentions) != 1 || media.Path != upload.DirectPath {
			t.Fatal(tc, err)
		}
		if tc.kind == "document" && (n.Body != "caption" || media.Metadata.Filename != "example.pdf") {
			t.Fatal("document metadata")
		}
		e.IsViewOnce = true
		if _, _, err = incomingMedia(e, self, types.EmptyJID); err == nil {
			t.Fatal("view once")
		}
		e.IsViewOnce = false
		if m.ImageMessage != nil {
			m.ImageMessage.ViewOnce = proto.Bool(true)
			if _, _, err = incomingMedia(e, self, types.EmptyJID); err == nil {
				t.Fatal("inner view once")
			}
		}
		m.Conversation = proto.String("other")
		if _, _, err = incomingMedia(e, self, types.EmptyJID); err == nil {
			t.Fatal("mixed content")
		}
	}
}
