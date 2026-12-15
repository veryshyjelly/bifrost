package devicestore

import (
	"bytes"
	"compress/zlib"
	"io"

	"github.com/veryshyjelly/bifrost/internal/identity"
	native "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// pendingSync recognizes only unsolicited startup notifications. Retention is
// not a successful download or a completed import. In particular, on-demand
// responses must never get detached from their requesting operation.
func (b *Inbox) pendingSync(e *events.Message) bool {
	n := e.Message.GetProtocolMessage().GetHistorySyncNotification()
	if n == nil || n.SyncType == nil || !native.PrimaryPeer(e, b.self, b.lid) || len(n.ProtoReflect().GetUnknown()) != 0 {
		return false
	}
	switch n.GetSyncType() {
	case waE2E.HistorySyncType_INITIAL_BOOTSTRAP, waE2E.HistorySyncType_PUSH_NAME, waE2E.HistorySyncType_NON_BLOCKING_DATA:
	default:
		return false
	}
	want := &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_HISTORY_SYNC_NOTIFICATION.Enum(), HistorySyncNotification: n}}
	if !proto.Equal(e.Message, want) {
		return false
	}
	if n.InitialHistBootstrapInlinePayload == nil {
		return n.GetFileLength() > 0 && identity.ValidMediaPath(n.GetDirectPath()) && len(n.FileSHA256) == 32 && len(n.FileEncSHA256) == 32 && len(n.MediaKey) == 32
	}
	if n.GetDirectPath() != "" {
		return false
	}
	buf := bytes.NewReader(n.InitialHistBootstrapInlinePayload)
	z, err := zlib.NewReader(buf)
	if err != nil {
		return false
	}
	const limit = 8 << 20
	raw, err := io.ReadAll(io.LimitReader(z, limit+1))
	closeErr := z.Close()
	if err != nil || closeErr != nil || len(raw) > limit || buf.Len() != 0 {
		return false
	}
	// Check framing and metadata without allocating conversations or messages.
	var seen, chunk bool
	for len(raw) > 0 {
		field, kind, size := protowire.ConsumeField(raw)
		if size < 0 {
			return false
		}
		if field == 1 || field == 5 {
			if kind != protowire.VarintType {
				return false
			}
			_, _, offset := protowire.ConsumeTag(raw)
			v, _ := protowire.ConsumeVarint(raw[offset:])
			if field == 1 {
				if seen || v != uint64(n.GetSyncType()) {
					return false
				}
				seen = true
			} else {
				if chunk || v != uint64(n.GetChunkOrder()) {
					return false
				}
				chunk = true
			}
		}
		raw = raw[size:]
	}
	// PUSH_NAME may carry its order only on the authenticated notification.
	return seen && (chunk || n.GetChunkOrder() == 0 || n.GetSyncType() == waE2E.HistorySyncType_PUSH_NAME)
}
