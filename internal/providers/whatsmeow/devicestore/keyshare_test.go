package devicestore

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func testKeyShare(t *testing.T, ctx context.Context, b *Inbox, s *Session) {
	t.Helper()
	key := func(id, value byte) *waE2E.AppStateSyncKey {
		return &waE2E.AppStateSyncKey{KeyID: &waE2E.AppStateSyncKeyId{KeyID: []byte{id}}, KeyData: &waE2E.AppStateSyncKeyData{KeyData: bytes.Repeat([]byte{value}, 32), Timestamp: proto.Int64(100), Fingerprint: &waE2E.AppStateSyncKeyFingerprint{RawID: proto.Uint32(7)}}}
	}
	share := &waE2E.AppStateSyncKeyShare{Keys: []*waE2E.AppStateSyncKey{key(1, 1), key(2, 2)}}
	msg := &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_APP_STATE_SYNC_KEY_SHARE.Enum(), AppStateSyncKeyShare: share}}
	phone := s.Device.GetJID().ToNonAD()
	info := types.MessageInfo{ID: "keys", Category: "peer", Timestamp: time.Now().UTC().Truncate(time.Second), MessageSource: types.MessageSource{Sender: phone, Chat: phone, IsFromMe: true}}
	envelope := wm.EventBufferEnvelope{Type: "msg", Version: 2, Info: info}
	raw, err := proto.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []byte{41, 42} {
		if err = b.DoDecryptionTxn(ctx, func(tx context.Context) error { return b.stage(tx, [32]byte{h}, record{envelope, append(raw, 1)}) }); err != nil {
			t.Fatal(err)
		}
		done, err := b.Handoff(ctx, func(context.Context, *events.Message) error {
			t.Fatal("key share entered chat admission")
			return ErrEvidence
		})
		if !done || err != nil {
			t.Fatal("handoff", err)
		}
	}
	event := &events.Message{Info: info, Message: msg, RawMessage: msg}
	reject := func() {
		t.Helper()
		if err := b.db.DoTxn(ctx, nil, func(tx context.Context) error { return b.saveKeyShare(tx, event) }); !errors.Is(err, ErrEvidence) {
			t.Fatal("accepted invalid keys", err)
		}
	}
	event.Info.IsFromMe = false
	reject()
	event.Info.IsFromMe = true
	msg.Conversation = proto.String("mixed")
	reject()
	msg.Conversation = nil
	share.Keys = []*waE2E.AppStateSyncKey{key(3, 3), key(1, 9)}
	reject()
	for _, id := range []byte{1, 2, 3} {
		saved, err := s.Device.AppStateKeys.GetAppStateSyncKey(ctx, []byte{id})
		if err != nil || id == 3 && saved != nil || id != 3 && (saved == nil || !bytes.Equal(saved.Data, bytes.Repeat([]byte{id}, 32))) {
			t.Fatal("conflict changed stored evidence", err)
		}
	}
}
