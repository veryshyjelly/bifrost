package identity

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

const nativeSendPrefix = "3EB0"

// NativeSendID is the persistent v1 correlation used by the native sender.
// A match is NOT evidence of delivery: callers also need the confirmed effect,
// original mapping and account binding. Never use it to retry an unknown send.
func NativeSendID(session, providerKey string) string {
	sum := sha256.Sum256([]byte("bifrost:text:v1\x00" + session + "\x00" + providerKey))
	return nativeSendPrefix + strings.ToUpper(hex.EncodeToString(sum[:9]))
}

// NativeSendFormat reserves the v1 namespace against legacy key fallback.
// It says nothing about the author or whether a message was actually sent.
func NativeSendFormat(id string) bool {
	return len(id) == len(nativeSendPrefix)+18 && strings.HasPrefix(id, nativeSendPrefix)
}

// NativeSendReceipt identifies a private packet acknowledged in this client
// generation. All fields come from the original send, not the retry requester.
type NativeSendReceipt struct {
	Session, Self, Chat, Stanza string
	Timestamp                   int64
}
