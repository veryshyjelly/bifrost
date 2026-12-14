package whatsmeow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/attachments"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

type uploader interface {
	Upload(context.Context, []byte, wm.MediaType) (wm.UploadResponse, error)
}

var _ uploader = (*wm.Client)(nil)

func (s *Sender) SendAudio(ctx context.Context, session string, p sdk.SendAudioRequest, key string) (*sdk.MessageResponse, error) {
	m := sdk.SendMediaRequest{ChatID: p.ChatID, URL: p.URL, Base64: p.Base64, Mimetype: p.Mimetype, Filename: p.Filename, Caption: p.Caption, QuotedMessageID: p.QuotedMessageID, Mentions: p.Mentions}
	return s.uploadPacket(ctx, session, "audio", m, p.PTT != nil && *p.PTT, key)
}
func (s *Sender) SendMedia(ctx context.Context, session, kind string, p sdk.SendMediaRequest, key string) (*sdk.MessageResponse, error) {
	if kind == "audio" {
		return nil, delivery.ErrInvalid
	}
	return s.uploadPacket(ctx, session, kind, p, false, key)
}

// The relay opens the hash-verified frozen asset. Upload alone does not send a
// chat message. Never advance to SendMessage with a stale lease or mismatched file.
func (s *Sender) uploadPacket(ctx context.Context, session, kind string, p sdk.SendMediaRequest, ptt bool, key string) (*sdk.MessageResponse, error) {
	client, ok := s.client.(uploader)
	if !ok {
		return nil, delivery.ErrUnsupported
	}
	media := map[string]wm.MediaType{"photo": wm.MediaImage, "sticker": wm.MediaImage, "document": wm.MediaDocument, "video": wm.MediaVideo, "audio": wm.MediaAudio}[kind]
	if media == "" || p.URL != "" || p.Mimetype == "" || p.Base64 == "" {
		return nil, delivery.ErrInvalid
	}
	if (kind == "audio" || kind == "sticker") && p.Caption != "" {
		return nil, delivery.ErrUnsupported
	}
	to, ci, err := s.address(ctx, session, key, p.ChatID, p.QuotedMessageID, p.Mentions)
	if err != nil {
		return nil, err
	}
	if kind == "sticker" && len(p.Base64) > base64.StdEncoding.EncodedLen(int(attachments.WhatsAppStickerBudget)) {
		return nil, delivery.ErrInvalid
	}
	data, err := base64.StdEncoding.Strict().DecodeString(p.Base64)
	if err != nil || len(data) == 0 {
		return nil, delivery.ErrInvalid
	}
	var animated bool
	if kind == "sticker" {
		if p.Mimetype != "image/webp" || int64(len(data)) > attachments.WhatsAppStickerBudget {
			return nil, delivery.ErrInvalid
		}
		info, err := attachments.InspectWebP(data)
		if err != nil || info.Width != 512 || info.Height != 512 {
			return nil, delivery.ErrInvalid
		}
		total := 0
		for _, d := range info.Durations {
			total += d
			if d < 8 || total > 10001 {
				return nil, delivery.ErrInvalid
			}
		}
		animated = info.Animated
	}
	digest := sha256.Sum256(data)
	var result *sdk.MessageResponse
	err = s.withTransport(ctx, session, func(call context.Context) error {
		u, err := client.Upload(call, data, media)
		if err != nil {
			return delivery.ErrLocalRetry
		}
		if u.URL == "" || u.DirectPath == "" || len(u.MediaKey) != 32 || len(u.FileEncSHA256) != 32 || !bytes.Equal(u.FileSHA256, digest[:]) || u.FileLength != uint64(len(data)) {
			return delivery.ErrIncomplete
		}
		packet := mediaPacket(kind, p, ci, u, ptt, animated)
		result, err = s.writePacket(call, to, packet, stanza(session, key))
		return err
	})
	return result, err
}

func mediaPacket(kind string, p sdk.SendMediaRequest, ci *waE2E.ContextInfo, u wm.UploadResponse, ptt, animated bool) *waE2E.Message {
	m := &waE2E.Message{}
	switch kind {
	case "photo":
		m.ImageMessage = &waE2E.ImageMessage{
			URL: &u.URL, DirectPath: &u.DirectPath, MediaKey: u.MediaKey,
			FileSHA256: u.FileSHA256, FileEncSHA256: u.FileEncSHA256, FileLength: &u.FileLength,
			Mimetype: &p.Mimetype, ContextInfo: ci, Caption: &p.Caption}
	case "video":
		m.VideoMessage = &waE2E.VideoMessage{
			URL: &u.URL, DirectPath: &u.DirectPath, MediaKey: u.MediaKey,
			FileSHA256: u.FileSHA256, FileEncSHA256: u.FileEncSHA256, FileLength: &u.FileLength,
			Mimetype: &p.Mimetype, ContextInfo: ci, Caption: &p.Caption, StreamingSidecar: u.StreamingSidecar}
	case "document":
		m.DocumentMessage = &waE2E.DocumentMessage{
			URL: &u.URL, DirectPath: &u.DirectPath, MediaKey: u.MediaKey,
			FileSHA256: u.FileSHA256, FileEncSHA256: u.FileEncSHA256, FileLength: &u.FileLength,
			Mimetype: &p.Mimetype, ContextInfo: ci, Caption: &p.Caption, FileName: &p.Filename}
	case "audio":
		m.AudioMessage = &waE2E.AudioMessage{
			URL: &u.URL, DirectPath: &u.DirectPath, MediaKey: u.MediaKey,
			FileSHA256: u.FileSHA256, FileEncSHA256: u.FileEncSHA256, FileLength: &u.FileLength,
			Mimetype: &p.Mimetype, ContextInfo: ci, PTT: &ptt, StreamingSidecar: u.StreamingSidecar}
	case "sticker":
		m.StickerMessage = &waE2E.StickerMessage{
			URL: &u.URL, DirectPath: &u.DirectPath, MediaKey: u.MediaKey,
			FileSHA256: u.FileSHA256, FileEncSHA256: u.FileEncSHA256, FileLength: &u.FileLength,
			Mimetype: &p.Mimetype, ContextInfo: ci, Width: proto.Uint32(512), Height: proto.Uint32(512), IsAnimated: &animated}
	}
	return m
}
