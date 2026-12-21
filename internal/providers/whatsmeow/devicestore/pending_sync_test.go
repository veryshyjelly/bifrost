package devicestore

import (
	"bytes"
	"compress/zlib"
	"context"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"testing"
	"time"
)

func testSyncStaging(t *testing.T, ctx context.Context, b *Inbox, s *Session) {
	phone := s.Device.GetJID().ToNonAD()
	info := types.MessageInfo{ID: "bootstrap", Category: "peer", Timestamp: time.Now().UTC().Truncate(time.Second), MessageSource: types.MessageSource{Sender: phone, Chat: phone, IsFromMe: true}}
	n := &waE2E.HistorySyncNotification{SyncType: waE2E.HistorySyncType_PUSH_NAME.Enum(), ChunkOrder: proto.Uint32(2)}
	msg := &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_HISTORY_SYNC_NOTIFICATION.Enum(), HistorySyncNotification: n}}
	e := &events.Message{Info: info, RawMessage: msg, Message: msg}
	compressed := func(raw ...byte) []byte {
		var buf bytes.Buffer
		z := zlib.NewWriter(&buf)
		if _, err := z.Write(raw); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	for _, bad := range [][]byte{compressed(8, 4, 40, 3), compressed(8, 0), compressed(8, 4, 8, 4), {0}} {
		n.InitialHistBootstrapInlinePayload = bad
		if b.pendingSync(e) {
			t.Fatal("accepted invalid framing")
		}
	}
	n.InitialHistBootstrapInlinePayload = compressed(8, 4)
	e.Info.IsFromMe = false
	if b.pendingSync(e) {
		t.Fatal("accepted foreign notification")
	}
	e.Info = info
	n.SyncType = waE2E.HistorySyncType_ON_DEMAND.Enum()
	n.InitialHistBootstrapInlinePayload = compressed(8, 6, 40, 2)
	if b.pendingSync(e) {
		t.Fatal("detached history request")
	}
	n.SyncType = waE2E.HistorySyncType_PUSH_NAME.Enum()
	n.InitialHistBootstrapInlinePayload = compressed(8, 4)
	raw, err := proto.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	hash := [32]byte{53}
	rec := record{Envelope: wm.EventBufferEnvelope{Type: "msg", Version: 2, Info: info}, Padded: append(raw, 1)}
	if err = b.DoDecryptionTxn(ctx, func(tx context.Context) error { return b.stage(tx, hash, rec) }); err != nil {
		t.Fatal(err)
	}
	var original, tag, retained []byte
	if err = b.db.QueryRow(ctx, `SELECT sealed FROM bifrost_inbox WHERE hash=$1`, hash[:]).Scan(&original); err != nil {
		t.Fatal(err)
	}
	reject := func(context.Context, *events.Message) error {
		t.Fatal("history entered live admission")
		return ErrEvidence
	}
	if _, err = b.db.Exec(ctx, `INSERT INTO bifrost_pending_sync(hash,sealed) VALUES($1,$2)`, hash[:], original); err != nil {
		t.Fatal(err)
	}
	if done, err := b.Handoff(ctx, reject); done || err == nil {
		t.Fatal("conflict advanced queue")
	}
	if _, err = b.db.Exec(ctx, `DELETE FROM bifrost_pending_sync WHERE hash=$1`, hash[:]); err != nil {
		t.Fatal(err)
	}
	if done, err := b.Handoff(ctx, reject); !done || err != nil {
		t.Fatal("could not stage", err)
	}
	if err = b.db.QueryRow(ctx, `SELECT i.binding,p.sealed FROM bifrost_inbox i JOIN bifrost_pending_sync p USING(hash) WHERE i.hash=$1 AND i.sealed IS NULL`, hash[:]).Scan(&tag, &retained); err != nil || !bytes.Equal(original, retained) {
		t.Fatal("lost ciphertext", err)
	}
	if got, err := b.open(hash, tag, retained); err != nil || !bytes.Equal(got.Padded, rec.Padded) {
		t.Fatal("lost envelope", err)
	}
}
