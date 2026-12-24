package identity

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
)

// NativeText is provider-independent decrypted text. Self is taken from the
// verified device, not a peer field. No credential or original protobuf here.
type NativeText struct {
	Chat, Sender, Self, Stanza, Body, Name, Quote, QuoteSender, SenderPhone string
	Mentions                                                                []string
	Own                                                                     bool
	Timestamp                                                               int64
}

func validNativeSource(m sdk.ChatHistoryMessage) bool {
	if m.Order != nil || m.Product != nil || m.Call != nil {
		return false
	}
	if m.Media != nil {
		return m.Location == nil && m.Poll == nil && validMedia(m.Type, m.Media)
	}
	if m.Type == sdk.MsgText {
		return m.Location == nil && m.Poll == nil && m.Body != ""
	}
	return (NativeStructured{NativeText: NativeText{Body: m.Body}, Kind: m.Type, Location: m.Location, Poll: m.Poll}).Valid()
}
func NativeSourceEvent(account, session, chat string, m sdk.ChatHistoryMessage) (delivery.Event, error) {
	if account == "" || session == "" || chat == "" || m.ID == "" || !validNativeSource(m) {
		return delivery.Event{}, delivery.ErrInvalid
	}
	event := sdk.EventMessageReceived
	if m.FromMe {
		event = sdk.EventMessageSent
	}
	key := sourceKey(account, chat, m)
	raw, err := json.Marshal(map[string]any{"event": event, "accountId": account, "sessionId": session, "idempotencyKey": key, "data": m})
	if err != nil {
		return delivery.Event{}, err
	}
	return delivery.Event{AccountID: account, Dedup: "wm:" + key, Stream: "wa:" + chat, Kind: "wa", Payload: raw}, nil
}
func sourceKey(account, chat string, m sdk.ChatHistoryMessage) string {
	version := "text-v1"
	if m.Type != sdk.MsgText {
		version = "structured-v1:" + string(m.Type)
	}
	raw, _ := json.Marshal([]string{version, account, chat, m.ID})
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}
func nativeSourceKey(job delivery.Job, key, event string, m sdk.ChatHistoryMessage) bool {
	chat, ok := strings.CutPrefix(job.Stream, "wa:")
	return ok && chat != "" && job.Dedup == "wm:"+key && key == sourceKey(job.AccountID, chat, m) && validNativeSource(m) && m.FromMe == (event == sdk.EventMessageSent)
}

// NativeTarget is independently scoped source evidence, never a parsed legacy ID.
type NativeTarget struct {
	Stanza, Sender, Body string
	// Only populated for a verified captionless source. Never includes retrieval keys.
	Session  string
	Kind     sdk.MessageType
	Media    *sdk.ChatHistoryMedia
	Location *sdk.MessageLocation
	Poll     *sdk.ChatHistoryPoll
}

// NativeInteraction comes from a bound native key, independent of quoted text.
type NativeInteraction struct {
	Kind           string // original outbound relay kind; empty for text or independent inbox keys
	Stanza, Sender string
	Own            bool
}
