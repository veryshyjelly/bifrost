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
func ValidMediaPath(path string) bool {
	u, err := url.ParseRequestURI(path)
	return err == nil && strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") && !strings.ContainsAny(path, "#\\") && len(path) <= 8192 && u.RawQuery != ""
}
func (m NativeMedia) Valid() bool {
	return ValidMediaPath(m.Path) && m.validDescriptor()
}

// OmittedStatus distinguishes an absent path from a malformed or unsafe one.
func (m NativeMedia) OmittedStatus() bool {
	return m.Path == "" && m.StatusType() != "" && m.validDescriptor()
}

func (m NativeMedia) validDescriptor() bool {
	return validMedia(m.Kind, &m.Metadata) && len(m.Key) == 32 && len(m.PlainHash) == 32 && len(m.CipherHash) == 32 && IsPerson(m.Sender) && m.Posted > 0
}
func (m NativeMedia) StatusType() string {
	switch m.Kind {
	case sdk.MsgImage, sdk.MsgVideo, sdk.MsgVoice:
		return string(m.Kind)
	}
	return ""
}
