package identity

import (
	"net/url"
	"strings"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
)

// NativeMedia is private retrieval evidence. Only Metadata belongs in jobs.
type NativeMedia struct {
	Kind                       sdk.MessageType
	Metadata                   sdk.ChatHistoryMedia
	Path                       string
	Key, PlainHash, CipherHash []byte
	Sender                     string
	Posted                     int64
}

func validMedia(kind sdk.MessageType, m *sdk.ChatHistoryMedia) bool {
	switch kind {
	case sdk.MsgImage, sdk.MsgVideo, sdk.MsgAudio, sdk.MsgVoice, sdk.MsgDocument, sdk.MsgSticker:
		return m != nil && m.SizeBytes > 0 && m.SizeBytes <= 1<<53-1 && m.Data == "" && !m.Omitted && m.Mimetype != "" && !strings.ContainsAny(m.Mimetype+m.Filename, "\r\n\x00")
	}
	return false
}
func (m NativeMedia) Valid() bool {
	u, err := url.ParseRequestURI(m.Path)
	return err == nil && strings.HasPrefix(m.Path, "/") && !strings.HasPrefix(m.Path, "//") && !strings.ContainsAny(m.Path, "#\\") && len(m.Path) <= 8192 && u.RawQuery != "" && validMedia(m.Kind, &m.Metadata) && len(m.Key) == 32 && len(m.PlainHash) == 32 && len(m.CipherHash) == 32 && IsPerson(m.Sender) && m.Posted > 0
}
func (m NativeMedia) StatusType() string {
	switch m.Kind {
	case sdk.MsgImage, sdk.MsgVideo, sdk.MsgVoice:
		return string(m.Kind)
	}
	return ""
}
