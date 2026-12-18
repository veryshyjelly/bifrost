package whatsmeow

import (
	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

// A quote is a preview, not a second media send. Never include a download
// path, keys, thumbnail bytes or a new poll secret in the quoted message.
func quotedContent(session string, t identity.NativeTarget) (*waE2E.Message, error) {
	if t.Body != "" {
		return &waE2E.Message{Conversation: proto.String(t.Body)}, nil
	}
	if session == "" || t.Session != session {
		return nil, delivery.ErrIncomplete
	}
	q := &waE2E.Message{}
	if m := t.Media; m != nil {
		if m.Mimetype == "" || m.SizeBytes <= 0 || m.Omitted || m.Data != "" || t.Location != nil || t.Poll != nil {
			return nil, delivery.ErrIncomplete
		}
		size := proto.Uint64(uint64(m.SizeBytes))
		switch t.Kind {
		case sdk.MsgImage:
			q.ImageMessage = &waE2E.ImageMessage{Mimetype: &m.Mimetype, FileLength: size}
		case sdk.MsgVideo:
			q.VideoMessage = &waE2E.VideoMessage{Mimetype: &m.Mimetype, FileLength: size}
		case sdk.MsgDocument:
			q.DocumentMessage = &waE2E.DocumentMessage{Mimetype: &m.Mimetype, FileLength: size, FileName: &m.Filename}
		case sdk.MsgAudio, sdk.MsgVoice:
			q.AudioMessage = &waE2E.AudioMessage{Mimetype: &m.Mimetype, FileLength: size, PTT: proto.Bool(t.Kind == sdk.MsgVoice)}
		case sdk.MsgSticker:
			q.StickerMessage = &waE2E.StickerMessage{Mimetype: &m.Mimetype, FileLength: size}
		default:
			return nil, delivery.ErrIncomplete
		}
		return q, nil
	}
	n := identity.NativeStructured{Kind: t.Kind, Location: t.Location, Poll: t.Poll}
	if !n.Valid() {
		return nil, delivery.ErrIncomplete
	}
	switch t.Kind {
	case sdk.MsgLocation:
		q.LocationMessage = &waE2E.LocationMessage{DegreesLatitude: &t.Location.Latitude, DegreesLongitude: &t.Location.Longitude}
	case sdk.MsgPoll:
		poll := &waE2E.PollCreationMessage{Name: &t.Poll.Name, SelectableOptionsCount: proto.Uint32(1)}
		if t.Poll.AllowMultipleAnswers {
			poll.SelectableOptionsCount = proto.Uint32(0)
		}
		for _, option := range t.Poll.Options {
			poll.Options = append(poll.Options, &waE2E.PollCreationMessage_Option{OptionName: proto.String(option)})
		}
		q.PollCreationMessage = poll
	default:
		return nil, delivery.ErrIncomplete
	}
	return q, nil
}
