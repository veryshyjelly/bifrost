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

// NativeTextEvent retains the worker's historical payload layout. Only the
// ownership-bound admission path may enqueue a wm: key, never an HTTP handler.
func NativeTextEvent(account, session, chat string, m sdk.ChatHistoryMessage) (delivery.Event, error) {
	if account == "" || session == "" || chat == "" || m.ID == "" || m.Type != sdk.MsgText {
		return delivery.Event{}, delivery.ErrInvalid
	}
	event := sdk.EventMessageReceived
	if m.FromMe {
		event = sdk.EventMessageSent
	}
	key := textKey(account, chat, m.ID)
	raw, err := json.Marshal(map[string]any{"event": event, "accountId": account, "sessionId": session, "idempotencyKey": key, "data": m})
	if err != nil {
		return delivery.Event{}, err
	}
	return delivery.Event{AccountID: account, Dedup: "wm:" + key, Stream: "wa:" + chat, Kind: "wa", Payload: raw}, nil
}
func textKey(account, chat, id string) string {
	raw, _ := json.Marshal([]string{"text-v1", account, chat, id})
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}
func nativeTextKey(job delivery.Job, key, event string, m sdk.ChatHistoryMessage) bool {
	chat, ok := strings.CutPrefix(job.Stream, "wa:")
	return ok && chat != "" && job.Dedup == "wm:"+key && key == textKey(job.AccountID, chat, m.ID) && m.Type == sdk.MsgText && m.FromMe == (event == sdk.EventMessageSent)
}

// NativeTarget is independently scoped source evidence, never a parsed legacy ID.
type NativeTarget struct{ Stanza, Sender, Body string }

// NativeInteraction comes from a bound native key, independent of quoted text.
type NativeInteraction struct {
	Stanza, Sender string
	Own            bool
}
