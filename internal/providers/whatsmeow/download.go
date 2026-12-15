package whatsmeow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"time"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/attachments"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/providers"
	wa "github.com/veryshyjelly/bifrost/internal/providers/openwa"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

type MediaStore interface {
	NativeMedia(context.Context, string, string, string) (identity.NativeMedia, bool, error)
}
type downloader interface {
	DownloadMediaWithPath(context.Context, string, []byte, []byte, []byte, wm.MediaType, string, bool) ([]byte, error)
	SetMediaHTTPClient(*http.Client)
}

type MediaSource struct {
	sender *Sender
	store  MediaStore
	client downloader
	limit  int64
}

var _ attachments.WhatsApp = (*MediaSource)(nil)
var _ downloader = (*wm.Client)(nil)

type wireLimit struct{}
type mediaTransport struct {
	base  http.RoundTripper
	limit int64
}

func (t mediaTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || r.URL.User != nil {
		return nil, providers.ErrInvalidRequest
	}
	cap := t.limit
	if size, ok := r.Context().Value(wireLimit{}).(int64); ok {
		cap = min(cap, size)
	}
	resp, err := t.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	// CBC always adds padding, followed by a truncated 10-byte HMAC.
	resp.Body = http.MaxBytesReader(nil, resp.Body, (cap/16+1)*16+10)
	return resp, nil
}

// NewMediaSource must run on the fresh SDK client before connecting. The SDK
// buffers ciphertext, so limiting only the returned plaintext is insufficient.
func NewMediaSource(sender *Sender, store MediaStore, limit int64) (*MediaSource, error) {
	if sender == nil || store == nil || limit <= 0 || limit > 1<<53-1 {
		return nil, delivery.ErrInvalid
	}
	client, ok := sender.client.(downloader)
	if !ok {
		return nil, delivery.ErrUnsupported
	}
	client.SetMediaHTTPClient(&http.Client{Transport: mediaTransport{http.DefaultTransport, limit}, Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }})
	return &MediaSource{sender, store, client, limit}, nil
}

func (s *MediaSource) valid(session, chat, id string, max int64) bool {
	return session == s.sender.session && chat != "" && id != "" && max > 0 && max <= s.limit
}

// There is no native byte archive. The relay checks frozen and Telegram copies
// before reaching this explicit cache miss.
func (s *MediaSource) StoredMessageMedia(_ context.Context, session, chat, id string, max int64) (wa.StoredMedia, error) {
	if !s.valid(session, chat, id, max) || chat == types.StatusBroadcastJID.String() {
		return wa.StoredMedia{}, providers.ErrInvalidRequest
	}
	return wa.StoredMedia{}, &providers.Error{Service: "whatsmeow", Status: 404, Code: "MEDIA_NOT_STORED"}
}
func (s *MediaSource) StoredStatusMedia(ctx context.Context, session, id string, max int64) (wa.StoredMedia, error) {
	return s.fetch(ctx, session, types.StatusBroadcastJID.String(), id, max)
}
func (s *MediaSource) SourceMedia(ctx context.Context, session, chat, id string, max int64) (*sdk.MessageMediaDownload, error) {
	if chat == types.StatusBroadcastJID.String() {
		return nil, providers.ErrInvalidRequest
	}
	result, err := s.fetch(ctx, session, chat, id, max)
	if err != nil {
		return nil, err
	}
	return &sdk.MessageMediaDownload{Body: io.NopCloser(bytes.NewReader(result.Data)), Filename: result.Filename, Mimetype: result.MIME}, nil
}
func unavailable() error {
	return &providers.Error{Service: "whatsmeow", Status: 404, Code: "MEDIA_SOURCE_UNAVAILABLE"}
}
func (s *MediaSource) fetch(ctx context.Context, session, chat, id string, max int64) (wa.StoredMedia, error) {
	var out wa.StoredMedia
	if !s.valid(session, chat, id, max) {
		return out, providers.ErrInvalidRequest
	}
	err := s.sender.withTransport(ctx, session, func(call context.Context) error {
		m, found, err := s.store.NativeMedia(call, session, chat, id)
		if err != nil {
			return delivery.ErrLocalRetry
		}
		if !found {
			return unavailable()
		}
		if !m.Valid() {
			return delivery.ErrIncomplete
		}
		if chat == types.StatusBroadcastJID.String() {
			if m.StatusType() == "" || m.Posted <= time.Now().Unix()-86400 {
				return unavailable()
			}
		}
		if m.Metadata.SizeBytes > max {
			return attachments.TooLarge()
		}
		kind := map[sdk.MessageType]wm.MediaType{sdk.MsgImage: wm.MediaImage, sdk.MsgSticker: wm.MediaImage, sdk.MsgVideo: wm.MediaVideo, sdk.MsgAudio: wm.MediaAudio, sdk.MsgVoice: wm.MediaAudio, sdk.MsgDocument: wm.MediaDocument}[m.Kind]
		data, err := s.client.DownloadMediaWithPath(context.WithValue(call, wireLimit{}, m.Metadata.SizeBytes), m.Path, m.CipherHash, m.PlainHash, m.Key, kind, "", false)
		if call.Err() != nil || s.sender.check() != nil {
			return delivery.ErrLocalRetry
		}
		if errors.Is(err, wm.ErrMediaDownloadFailedWith404) || errors.Is(err, wm.ErrMediaDownloadFailedWith410) {
			return unavailable()
		}
		if err != nil || int64(len(data)) != m.Metadata.SizeBytes || sha256.Sum256(data) != [32]byte(m.PlainHash) {
			return delivery.ErrLocalRetry
		}
		out = wa.StoredMedia{Data: data, MIME: m.Metadata.Mimetype, Filename: m.Metadata.Filename}
		return nil
	})
	return out, err
}
