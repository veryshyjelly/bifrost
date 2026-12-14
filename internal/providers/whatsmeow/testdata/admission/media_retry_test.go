// Offline task 2.6. One incoming group image, one request, no durable key store.
package whatsmeow

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	retry "go.mau.fi/whatsmeow/proto/waMmsRetry"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"go.mau.fi/whatsmeow/util/gcmutil"
	"google.golang.org/protobuf/proto"
)

const imageLimit = 128 // fixture only
const replacementPath = "/fresh?fixture=1"

// In-memory transport. Enforce a ciphertext bound before the SDK buffers
// the response, independently of both advertised lengths.
type imageSource struct {
	body []byte
	gets int
}

func (s *imageSource) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != "GET" || r.URL.Host != "media.invalid" {
		return nil, errEvidence
	}
	s.gets++
	resp := &http.Response{StatusCode: 200, ContentLength: -1, Header: make(http.Header), Body: http.NoBody, Request: r}
	switch r.URL.Path {
	case "/expired":
		resp.StatusCode = 410
	case "/fresh":
		resp.Body = http.MaxBytesReader(nil, io.NopCloser(bytes.NewReader(s.body)), imageLimit+16+mediaHMACLength)
	default:
		return nil, errEvidence
	}
	return resp, nil
}

func downloadImage(ctx context.Context, c *Client, img *waE2E.ImageMessage) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if img.GetFileLength() == 0 || img.GetFileLength() > imageLimit || len(img.MediaKey) != 32 || len(img.FileSHA256) != 32 || len(img.FileEncSHA256) != 32 || bytes.Equal(img.FileSHA256, img.FileEncSHA256) {
		return nil, errEvidence
	}
	data, err := c.Download(ctx, img)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(data)
	if uint64(len(data)) != img.GetFileLength() || !bytes.Equal(hash[:], img.FileSHA256) {
		return nil, errEvidence
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return data, nil
}

func recoverImage(ctx context.Context, c *Client, info types.MessageInfo, original *waE2E.ImageMessage, replies <-chan *events.MediaRetry) ([]byte, error) {
	img := proto.CloneOf(original)
	data, err := downloadImage(ctx, c, img)
	if !errors.Is(err, ErrMediaDownloadFailedWith410) {
		return data, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = c.SendMediaRetryReceipt(ctx, &info, img.MediaKey); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case e := <-replies:
		if e == nil || e.MessageID != info.ID || e.ChatID != info.Chat || e.FromMe != info.IsFromMe || e.SenderID != info.Sender || e.Error != nil || len(e.IV) != 12 {
			return nil, errEvidence
		}
		n, err := DecryptMediaRetryNotification(e, img.MediaKey)
		if err != nil || n.GetResult() != retry.MediaRetryNotification_SUCCESS || n.GetStanzaID() != info.ID || n.GetDirectPath() != replacementPath {
			return nil, errEvidence
		}
		img.DirectPath = proto.String(n.GetDirectPath())
		return downloadImage(ctx, c, img)
	}
}

func imageReply(t *testing.T, info types.MessageInfo, key []byte, n *retry.MediaRetryNotification) *events.MediaRetry {
	t.Helper()
	plain, err := proto.Marshal(n)
	if err != nil {
		t.Fatal(err)
	}
	iv := make([]byte, 12)
	rand.Read(iv)
	enc, err := gcmutil.Encrypt(getMediaRetryKey(key), iv, plain, []byte(info.ID))
	if err != nil {
		t.Fatal(err)
	}
	return &events.MediaRetry{ChatID: info.Chat, SenderID: info.Sender, MessageID: info.ID, FromMe: info.IsFromMe, IV: iv, Ciphertext: enc}
}

func TestInboxImageRetry(t *testing.T) {
	for _, mode := range []string{"success", "cancel waiting", "wrong chat", "wrong sender", "wrong direction", "wrong message", "wrong stanza", "tampered", "bad iv", "unavailable", "wrong path", "oversize body", "wrong length", "corrupt file"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c := fixtureClient(t)
			peer := attach(t, c)
			info := types.MessageInfo{ID: "image-fixture", MessageSource: types.MessageSource{Chat: types.NewJID("123", types.GroupServer), IsGroup: true, Sender: types.NewJID("456", types.HiddenUserServer)}}
			data := bytes.Repeat([]byte{42}, imageLimit)
			key, body := fixtureMedia(t, data, MediaImage)
			hash, encHash := sha256.Sum256(data), sha256.Sum256(body)
			img := &waE2E.ImageMessage{MediaKey: key, FileLength: proto.Uint64(imageLimit), FileSHA256: hash[:], FileEncSHA256: encHash[:], DirectPath: proto.String("/expired?fixture=1")}
			source := &imageSource{body: body}
			c.mediaConnCache = &MediaConn{FetchedAt: time.Now(), TTL: 300, Hosts: []MediaConnHost{{Hostname: "media.invalid"}}}
			c.SetMediaHTTPClient(&http.Client{Transport: source})
			n := &retry.MediaRetryNotification{Result: retry.MediaRetryNotification_SUCCESS.Enum(), StanzaID: proto.String(info.ID), DirectPath: proto.String(replacementPath)}
			switch mode {
			case "wrong stanza":
				n.StanzaID = proto.String("other")
			case "unavailable":
				n.Result = retry.MediaRetryNotification_NOT_FOUND.Enum()
			case "wrong path":
				n.DirectPath = proto.String("https://other.invalid/")
			case "oversize body":
				source.body = append(body, 0)
			case "wrong length":
				img.FileLength = proto.Uint64(imageLimit - 1)
			case "corrupt file":
				source.body[0] ^= 1
			}
			e := imageReply(t, info, key, n)
			switch mode {
			case "wrong chat":
				e.ChatID = types.EmptyJID
			case "wrong sender":
				e.SenderID = types.EmptyJID
			case "wrong direction":
				e.FromMe = true
			case "wrong message":
				e.MessageID = "other"
			case "tampered":
				e.Ciphertext[0] ^= 1
			case "bad iv":
				e.IV = nil
			}
			original := proto.CloneOf(img)
			replies := make(chan *events.MediaRetry, 1)
			done := make(chan struct{})
			var got []byte
			var err error
			go func() { defer close(done); got, err = recoverImage(ctx, c, info, img, replies) }()
			receipt := checkFirstReceipt(t, readFrame(t, peer), "server-error", info.ID)
			rmr := receipt.GetChildByTag("rmr")
			if receipt.Attrs["to"] != c.getOwnID().ToNonAD() || rmr.Attrs["jid"] != info.Chat || rmr.Attrs["participant"] != info.Sender || rmr.Attrs["from_me"] != "false" {
				t.Fatal("wrong retry scope")
			}
			iv, _ := receipt.GetChildByTag("encrypt", "enc_iv").Content.([]byte)
			enc, _ := receipt.GetChildByTag("encrypt", "enc_p").Content.([]byte)
			if len(iv) != 12 {
				t.Fatal("invalid receipt IV")
			}
			plain, decryptErr := gcmutil.Decrypt(getMediaRetryKey(key), iv, enc, []byte(info.ID))
			var request retry.ServerErrorReceipt
			if decryptErr != nil || proto.Unmarshal(plain, &request) != nil || request.GetStanzaID() != info.ID {
				t.Fatal("receipt not bound to original image")
			}
			next := observe(t, peer)
			if mode == "cancel waiting" {
				cancel()
			} else {
				replies <- e
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("did not finish")
			}
			requireQuiet(t, c, next)
			if !proto.Equal(img, original) {
				t.Fatal("changed original evidence")
			}
			wantGets := 1
			switch mode {
			case "success", "oversize body", "wrong length", "corrupt file":
				wantGets = 2
			}
			if source.gets != wantGets {
				t.Fatal("unexpected GET count", source.gets)
			}
			if mode == "success" {
				if err != nil || !bytes.Equal(data, got) {
					t.Fatal("missing original bytes", err)
				}
			} else if got != nil || err == nil {
				t.Fatal("accepted failed recovery")
			}
			if mode == "cancel waiting" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if mode == "oversize body" {
				var limit *http.MaxBytesError
				if !errors.As(err, &limit) {
					t.Fatal("wire limit not enforced", err)
				}
			}
		})
	}
}

func TestInboxImageRetryPreflight(t *testing.T) {
	c := fixtureClient(t)
	peer := attach(t, c)
	next := observe(t, peer)
	source := &imageSource{}
	c.SetMediaHTTPClient(&http.Client{Transport: source})
	c.mediaConnCache = &MediaConn{FetchedAt: time.Now(), TTL: 300, Hosts: []MediaConnHost{{Hostname: "media.invalid"}}}
	for _, mode := range []string{"missing key", "oversize", "no length", "same digest", "canceled"} {
		ctx, cancel := context.WithCancel(t.Context())
		img := &waE2E.ImageMessage{MediaKey: make([]byte, 32), FileLength: proto.Uint64(1), FileSHA256: make([]byte, 32), FileEncSHA256: bytes.Repeat([]byte{1}, 32), DirectPath: proto.String("/expired?fixture=1")}
		want := errEvidence
		switch mode {
		case "missing key":
			img.MediaKey = nil
		case "oversize":
			img.FileLength = proto.Uint64(imageLimit + 1)
		case "no length":
			img.FileLength = nil
		case "same digest":
			img.FileEncSHA256 = img.FileSHA256
		case "canceled":
			cancel()
			want = context.Canceled
		}
		replies := make(chan *events.MediaRetry)
		close(replies)
		data, err := recoverImage(ctx, c, types.MessageInfo{ID: "fixture"}, img, replies)
		cancel()
		if !errors.Is(err, want) || data != nil || source.gets != 0 {
			t.Fatal(mode, err, source.gets)
		}
	}
	requireQuiet(t, c, next)
}
