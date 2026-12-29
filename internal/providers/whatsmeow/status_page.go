package whatsmeow

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"io"
	"time"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	hs "go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

const maxStatusPage = 8 << 20

// An initial page supplies individual posts, never proof of a complete listing.
// Keep the inbox envelope until every post commits. A replay uses the same
// source keys as a live event, including after a partially committed page.
func (r Receiver) statusPage(ctx context.Context, e *events.Message) error {
	p := e.Message.ProtocolMessage
	n := p.GetHistorySyncNotification()
	if p.GetType() != waE2E.ProtocolMessage_HISTORY_SYNC_NOTIFICATION || n.GetSyncType() != waE2E.HistorySyncType_INITIAL_STATUS_V3 || !oneContent(e.Message) {
		return delivery.ErrUnsupported
	}
	if !PrimaryPeer(e, r.Self, r.LID) || e.IsEdit || e.IsViewOnce || e.IsViewOnceV2 || e.IsViewOnceV2Extension || !proto.Equal(p, &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_HISTORY_SYNC_NOTIFICATION.Enum(), HistorySyncNotification: n}) {
		return delivery.ErrInvalid
	}
	data, err := r.statusBytes(ctx, n)
	if err != nil {
		return err
	}
	buf := bytes.NewReader(data)
	z, err := zlib.NewReader(buf)
	if err != nil {
		return delivery.ErrInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(z, maxStatusPage+1))
	closeErr := z.Close()
	if err != nil || closeErr != nil || len(raw) > maxStatusPage || buf.Len() != 0 {
		return delivery.ErrInvalid
	}
	if !boundedStatusRecords(raw) {
		return delivery.ErrInvalid
	}
	var page hs.HistorySync
	if (proto.UnmarshalOptions{RecursionLimit: 64}).Unmarshal(raw, &page) != nil || page.GetSyncType() != hs.HistorySync_INITIAL_STATUS_V3 || page.GetChunkOrder() != n.GetChunkOrder() {
		return delivery.ErrInvalid
	}
	// Validate every row before the first durable admission. Database failures
	// during the second pass still resume by the ordinary live source keys.
	type post struct {
		update identity.NativeUpdate
		media  *identity.NativeMedia
	}
	posts := make([]post, 0, len(page.StatusV3Messages))
	// The archive and media evidence are keyed by account and stanza, not author.
	seen := make(map[string]int)
	for i, row := range page.StatusV3Messages {
		if err := ctx.Err(); err != nil {
			return err
		}
		k := row.GetKey()
		if k == nil || k.FromMe == nil || k.GetRemoteJID() != types.StatusBroadcastJID.String() || k.GetID() == "" || row.GetMessageTimestamp() == 0 || row.GetMessageTimestamp() > identity.MaxNativeStatusSeconds {
			return delivery.ErrInvalid
		}
		if k.GetFromMe() {
			continue
		}
		author := row.GetParticipant()
		if author == "" {
			author = k.GetParticipant()
		}
		if parsePerson(author) == "" || k.GetParticipant() != "" && k.GetParticipant() != author {
			return delivery.ErrInvalid
		}
		sender, _ := types.ParseJID(author)
		key := k.GetID()
		if prior, ok := seen[key]; ok {
			if !proto.Equal(page.StatusV3Messages[prior], row) {
				return delivery.ErrInvalid
			}
			continue
		}
		seen[key] = i
		m := row.GetMessage()
		// Do not unwrap arbitrary protocol or nested sync records into posts.
		if !oneContent(m) || m.ProtocolMessage != nil {
			return delivery.ErrUnsupported
		}
		info := types.MessageInfo{ID: k.GetID(), Timestamp: time.Unix(int64(row.GetMessageTimestamp()), 0), PushName: row.GetPushName(), MessageSource: types.MessageSource{Chat: types.StatusBroadcastJID, Sender: sender, IsGroup: true}}
		event := &events.Message{Info: info, Message: m}
		if m.Conversation != nil || m.ExtendedTextMessage != nil {
			u, err := TextStatus(event, r.Self, r.LID)
			if err != nil {
				return err
			}
			posts = append(posts, post{update: u})
		} else {
			text, media, err := incomingMedia(event, r.Self, r.LID)
			if err != nil {
				return err
			}
			posts = append(posts, post{update: identity.NativeUpdate{NativeText: text}, media: &media})
		}
	}
	for _, p := range posts {
		if err := ctx.Err(); err != nil {
			return err
		}
		if p.media != nil {
			_, err = r.Store.AdmitNativeMedia(ctx, r.Fingerprint, r.Session, p.update.NativeText, *p.media)
		} else {
			_, err = r.Store.AdmitNativeUpdate(ctx, r.Fingerprint, r.Session, p.update)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (r Receiver) statusBytes(ctx context.Context, n *waE2E.HistorySyncNotification) ([]byte, error) {
	if b := n.InitialHistBootstrapInlinePayload; b != nil {
		if len(b) == 0 || len(b) > maxStatusPage || n.GetDirectPath() != "" {
			return nil, delivery.ErrInvalid
		}
		return b, nil
	}
	size := n.GetFileLength()
	if r.media == nil || size == 0 || size > maxStatusPage || size > uint64(r.media.limit) || !identity.ValidMediaPath(n.GetDirectPath()) || len(n.MediaKey) != 32 || len(n.FileSHA256) != 32 || len(n.FileEncSHA256) != 32 {
		return nil, delivery.ErrInvalid
	}
	data, err := r.media.client.DownloadMediaWithPath(context.WithValue(ctx, wireLimit{}, int64(size)), n.GetDirectPath(), n.FileEncSHA256, n.FileSHA256, n.MediaKey, wm.MediaHistory, "", false)
	if err != nil {
		return nil, delivery.ErrLocalRetry
	}
	if uint64(len(data)) != size || sha256.Sum256(data) != [32]byte(n.FileSHA256) {
		return nil, delivery.ErrInvalid
	}
	return data, nil
}

// Count before unmarshalling: even an empty embedded message allocates a
// WebMessageInfo. Bound accompanying mapping records too. They are not alias evidence.
func boundedStatusRecords(raw []byte) bool {
	count, mappings := 0, 0
	for len(raw) > 0 {
		field, kind, n := protowire.ConsumeField(raw)
		if n < 0 {
			return false
		}
		if field == 3 { // HistorySync.statusV3Messages
			count++
			if kind != protowire.BytesType || count > 4096 {
				return false
			}
		} else if field == 15 { // HistorySync.phoneNumberToLidMappings
			mappings++
			if kind != protowire.BytesType || mappings > 4096 {
				return false
			}
		} else if kind != protowire.VarintType || field != 1 && field != 5 && field != 6 {
			return false
		}
		raw = raw[n:]
	}
	return true
}
