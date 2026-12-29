package identity

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
)

// MaxNativeStatusSeconds keeps the millisecond postedAt within the exact JSON integer range.
const MaxNativeStatusSeconds = (1<<53 - 1) / 1000

// NativeUpdate separates the actor and outer stanza from the target author
// and original stanza. Neither peer-supplied field may create a binding.
type NativeUpdate struct {
	NativeText
	StatusMedia        string
	StatusMediaOmitted bool
	Event              string
	Target, Author     string
	VoteHashes         [][32]byte
	Selected           []string
}

type updateEnvelope struct {
	Account string          `json:"accountId"`
	Session string          `json:"sessionId"`
	Event   string          `json:"event"`
	Key     string          `json:"idempotencyKey"`
	Stanza  string          `json:"nativeStanza"`
	Actor   string          `json:"nativeActor"`
	Data    json.RawMessage `json:"data"`
}

func (e updateEnvelope) key(stream string) string {
	raw, _ := json.Marshal([]string{"native-update-v1", e.Account, stream, e.Event, e.Actor, e.Stanza})
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}
func (n NativeUpdate) Job(account, session, chat, id string) (delivery.Event, error) {
	data := map[string]any{"chatId": chat, "messageId": id}
	switch n.Event {
	case sdk.EventStatusReceived:
		if chat != "status@broadcast" || n.Own || n.Timestamp <= 0 || n.Timestamp > MaxNativeStatusSeconds || (n.Body == "" && n.StatusMedia == "") {
			return delivery.Event{}, delivery.ErrInvalid
		}
		data = map[string]any{"statusId": n.Stanza, "contact": sdk.StatusContact{ID: n.Sender, PushName: n.Name}, "postedAt": n.Timestamp * 1000, "caption": n.Body, "type": "text", "hasMedia": false}
		if n.StatusMedia != "" {
			switch n.StatusMedia {
			case "image", "video", "voice":
				data["type"], data["hasMedia"] = n.StatusMedia, true
				if n.StatusMediaOmitted {
					data["mediaOmitted"] = true
				}
			default:
				return delivery.Event{}, delivery.ErrInvalid
			}
		}
	case sdk.EventPollVote:
		data["voterId"] = n.Sender
		data["pollMessageId"] = id
		data["selectedOptions"] = append([]string{}, n.Selected...)
	case sdk.EventMessageEdited:
		data["newBody"] = n.Body
		data["mentionedIds"] = append([]string{}, n.Mentions...)
	case sdk.EventMessageReaction:
		data["senderId"] = n.Sender
		data["reaction"] = n.Body
	case sdk.EventMessageRevoked:
		data["revokedId"] = id
	default:
		return delivery.Event{}, delivery.ErrUnsupported
	}
	stream := "wa:" + chat
	payload, err := json.Marshal(data)
	if err != nil {
		return delivery.Event{}, err
	}
	e := updateEnvelope{Account: account, Session: session, Event: n.Event, Stanza: n.Stanza, Actor: n.Sender, Data: payload}
	e.Key = e.key(stream)
	raw, err := json.Marshal(e)
	return delivery.Event{AccountID: account, Stream: stream, Kind: "wa", Dedup: "wm:" + e.Key, Payload: raw}, err
}
func NativeUpdateKey(j delivery.Job, key string) bool {
	var e updateEnvelope
	if j.Kind != "wa" || j.Dedup != "wm:"+key || json.Unmarshal(j.Payload, &e) != nil || e.Account != j.AccountID || e.Key != key || e.Stanza == "" || !IsPerson(e.Actor) || e.key(j.Stream) != key {
		return false
	}
	switch e.Event {
	case sdk.EventStatusReceived:
		return j.Stream == "wa:status@broadcast"
	case sdk.EventPollVote, sdk.EventMessageEdited, sdk.EventMessageReaction, sdk.EventMessageRevoked:
		return true
	}
	return false
}
