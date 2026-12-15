package whatsmeow

import (
	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type attachment interface {
	wm.DownloadableMessage
	GetMimetype() string
	GetFileLength() uint64
	GetContextInfo() *waE2E.ContextInfo
}

// Only copy the direct path and authenticated decryption inputs. In particular,
// never follow sender URLs or retain thumbnails or embedded quoted messages.
func incomingMedia(e *events.Message, self, lid types.JID) (identity.NativeText, identity.NativeMedia, error) {
	var zero identity.NativeText
	var media identity.NativeMedia
	m := e.Message
	if !oneContent(m) || m.ImageMessage.GetViewOnce() || m.VideoMessage.GetViewOnce() || m.AudioMessage.GetViewOnce() {
		return zero, media, delivery.ErrUnsupported
	}
	source := *e
	status := e.Info.Chat == types.StatusBroadcastJID
	if status {
		if e.Info.IsFromMe {
			return zero, media, delivery.ErrUnsupported
		}
		source.Info.Chat = e.Info.Sender.ToNonAD()
		source.Info.IsGroup = false
	}
	n, err := sourceIdentity(&source, self, lid)
	if err != nil {
		return zero, media, err
	}
	var a attachment
	switch {
	case m.ImageMessage != nil:
		a, media.Kind, n.Body = m.ImageMessage, sdk.MsgImage, m.ImageMessage.GetCaption()
	case m.VideoMessage != nil:
		a, media.Kind, n.Body = m.VideoMessage, sdk.MsgVideo, m.VideoMessage.GetCaption()
	case m.DocumentMessage != nil:
		a, media.Kind, n.Body = m.DocumentMessage, sdk.MsgDocument, m.DocumentMessage.GetCaption()
		media.Metadata.Filename = m.DocumentMessage.GetFileName()
	case m.AudioMessage != nil:
		a, media.Kind = m.AudioMessage, sdk.MsgAudio
		if m.AudioMessage.GetPTT() {
			media.Kind = sdk.MsgVoice
		}
	case m.StickerMessage != nil:
		a, media.Kind = m.StickerMessage, sdk.MsgSticker
	default:
		return zero, media, delivery.ErrUnsupported
	}
	if status {
		if media.StatusType() == "" {
			return zero, media, delivery.ErrUnsupported
		}
		n.Chat = types.StatusBroadcastJID.String()
	} else if err = applyContext(&n, a.GetContextInfo(), e.Info.Chat, lid); err != nil {
		return zero, media, err
	}
	media.Metadata.Mimetype = a.GetMimetype()
	media.Metadata.SizeBytes = int64(a.GetFileLength())
	media.Path, media.Key, media.PlainHash, media.CipherHash = a.GetDirectPath(), a.GetMediaKey(), a.GetFileSHA256(), a.GetFileEncSHA256()
	media.Sender, media.Posted = n.Sender, n.Timestamp
	if !media.Valid() && !(status && media.OmittedStatus()) {
		return zero, identity.NativeMedia{}, delivery.ErrInvalid
	}
	return n, media, nil
}
