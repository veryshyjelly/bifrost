package whatsmeow

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"testing"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/relay"
	wm "go.mau.fi/whatsmeow"
)

var _ relay.NativeWhatsApp = (*Sender)(nil)

type mediaClient struct {
	packetClient
	uploads int
	kind    wm.MediaType
	after   func()
}

func (c *mediaClient) Upload(_ context.Context, data []byte, kind wm.MediaType) (wm.UploadResponse, error) {
	c.kind = kind
	c.uploads++
	h := sha256.Sum256(data)
	if c.after != nil {
		c.after()
	}
	if c.result == "wrong" {
		h[0] ^= 1
	}
	return wm.UploadResponse{URL: "https://example.invalid/media", DirectPath: "/media", FileLength: uint64(len(data)), MediaKey: make([]byte, 32), FileEncSHA256: make([]byte, 32), FileSHA256: h[:]}, nil
}
func TestNativeMedia(t *testing.T) {
	ctx := t.Context()
	c := &mediaClient{}
	s, err := NewSender(ctx, "session", func() error { return nil }, c, c)
	if err != nil {
		t.Fatal(err)
	}
	p := sdk.SendMediaRequest{ChatID: packetChat, Base64: "YWJj", Caption: "hello", Mimetype: "image/jpeg", QuotedMessageID: "legacy", Mentions: []string{packetChat}}
	for _, kind := range []string{"photo", "video", "document"} {
		if kind == "video" {
			p.Mimetype = "video/mp4"
		}
		if kind == "document" {
			p.Mimetype = "application/pdf"
			p.Filename = "x.pdf"
		}
		r, err := s.SendMedia(ctx, "session", kind, p, kind)
		if err != nil || r.MessageID != stanza("session", kind) {
			t.Fatal(err)
		}
		switch kind {
		case "photo":
			m := c.packet.GetImageMessage()
			if c.kind != wm.MediaImage || m.GetCaption() != "hello" || m.GetContextInfo().GetStanzaID() != "original" || len(m.GetContextInfo().GetMentionedJID()) != 1 {
				t.Fatal(kind)
			}
		case "video":
			m := c.packet.GetVideoMessage()
			if c.kind != wm.MediaVideo || m.GetCaption() != "hello" || m.GetFileLength() != 3 {
				t.Fatal(kind)
			}
		case "document":
			m := c.packet.GetDocumentMessage()
			if c.kind != wm.MediaDocument || m.GetFileName() != "x.pdf" || m.GetCaption() != "hello" {
				t.Fatal(kind)
			}
		}
	}
	for _, ptt := range []bool{true, false} {
		a := sdk.SendAudioRequest{ChatID: packetChat, Base64: p.Base64, Mimetype: "audio/ogg", PTT: &ptt}
		if _, err := s.SendAudio(ctx, "session", a, "sound"); err != nil || c.kind != wm.MediaAudio || c.packet.GetAudioMessage() == nil || c.packet.AudioMessage.GetPTT() != ptt {
			t.Fatal(err)
		}
		a.Caption = "keep me"
		if _, err := s.SendAudio(ctx, "session", a, "bad"); err != delivery.ErrUnsupported {
			t.Fatal(err)
		}
	}
	if c.attempts != 5 || c.uploads != 5 {
		t.Fatal(c.attempts, c.uploads)
	}
}
func TestUploadBoundary(t *testing.T) {
	for _, mode := range []string{"wrong", "lost", "retired"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c := &mediaClient{}
			c.result = mode
			s, err := NewSender(ctx, "session", func() error { return nil }, c, c)
			if err != nil {
				t.Fatal(err)
			}
			want, attempts := delivery.ErrIncomplete, 0
			if mode == "retired" {
				c.after = cancel
				want = delivery.ErrLocalRetry
			}
			if mode == "lost" {
				want = delivery.ErrUncertain
				attempts = 1
			}
			p := sdk.SendMediaRequest{ChatID: packetChat, Base64: "YWJj", Mimetype: "image/jpeg"}
			if r, err := s.SendMedia(t.Context(), "session", "photo", p, "photo"); err != want || r != nil || c.attempts != attempts {
				t.Fatal(err, c.attempts)
			}
			if mode == "lost" {
				if _, err := s.SendMedia(t.Context(), "session", "photo", p, "photo"); err != delivery.ErrLocalRetry || c.uploads != 1 {
					t.Fatal(err)
				}
			}
		})
	}
}
func TestNativeStickerBudget(t *testing.T) {
	ctx := t.Context()
	c := &mediaClient{}
	s, err := NewSender(ctx, "session", func() error { return nil }, c, c)
	if err != nil {
		t.Fatal(err)
	}
	// Two solid-color 512x512 lossless WebPs generated with Pillow.
	for i, raw := range []string{"UklGRiwAAABXRUJQVlA4TCAAAAAv/8F/AAcQ0f/+BwQCyf7eMxTR/4z//Oc///nPf/7zfw==", "UklGRoQAAABXRUJQVlA4WAoAAAACAAAA/wEA/wEAQU5JTQYAAAAAAAAAAABBTk1GKAAAAAAAAAAAAP8BAP8BAGQAAAJWUDhMDwAAAC//wX8ABxDR//4HIqL/AQBBTk1GKAAAAAAAAAAAAP8BAP8BAGQAAABWUDhMDwAAAC//wX8ABxD9j/4HIqL/AQA="} {
		src, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, size := range []int{1000000, 1000002} {
			data := make([]byte, size)
			n := copy(data, src)
			copy(data[n:], "JUNK")
			binary.LittleEndian.PutUint32(data[n+4:], uint32(size-n-8))
			binary.LittleEndian.PutUint32(data[4:], uint32(size-8))
			p := sdk.SendMediaRequest{ChatID: packetChat, Mimetype: "image/webp", Base64: base64.StdEncoding.EncodeToString(data)}
			_, err = s.SendMedia(ctx, "session", "sticker", p, "sticker")
			if size > 1000000 {
				if err != delivery.ErrInvalid {
					t.Fatal(err)
				}
				continue
			}
			m := c.packet.GetStickerMessage()
			if err != nil || m.GetFileLength() != 1000000 || m.GetIsAnimated() != (i == 1) || m.GetWidth() != 512 {
				t.Fatal(err)
			}
		}
	}
	if c.uploads != 2 || c.attempts != 2 {
		t.Fatal(c.uploads, c.attempts)
	}
}
