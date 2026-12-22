package devicestore

import (
	"bytes"
	"context"
	"database/sql"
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
	evt := &events.Message{Info: info, Message: msg, RawMessage: msg}
	if err = b.db.DoTxn(ctx, nil, func(tx context.Context) error { return b.checkKeyShare(tx, evt, true) }); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("live verification did not wait for SDK", err)
	}
	for _, h := range []byte{41, 42} {
		if err = b.DoDecryptionTxn(ctx, func(tx context.Context) error {
			return b.stage(tx, [32]byte{h}, record{Envelope: envelope, Padded: append(raw, 1)})
		}); err != nil {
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
		if err := b.db.DoTxn(ctx, nil, func(tx context.Context) error { return b.checkKeyShare(tx, event, false) }); !errors.Is(err, ErrEvidence) {
			t.Fatal("accepted invalid keys", err)
		}
	}
	event.Info.IsFromMe = false
	reject()
	event.Info.IsFromMe = true
	msg.Conversation = proto.String("mixed")
	reject()
	msg.Conversation = nil
	// Context-bearing companion shares may confirm SDK work, never create it.
	event.Info.Sender = types.NewADJID(phone.User, 0, 3)
	msg.MessageContextInfo = &waE2E.MessageContextInfo{}
	if err := b.db.DoTxn(ctx, nil, func(tx context.Context) error { return b.checkKeyShare(tx, event, false) }); err != nil {
		t.Fatal("verified SDK rows", err)
	}
	share.Keys = []*waE2E.AppStateSyncKey{key(3, 3)}
	reject()
	if saved, err := s.Device.AppStateKeys.GetAppStateSyncKey(ctx, []byte{3}); err != nil || saved != nil {
		t.Fatal("created companion key")
	}
	share.Keys = []*waE2E.AppStateSyncKey{key(1, 9)}
	reject()
	event.Info.Sender = phone
	msg.MessageContextInfo = nil
	zero := key(4, 4)
	zero.KeyData.Timestamp = proto.Int64(0)
	share.Keys = []*waE2E.AppStateSyncKey{zero}
	reject()
	if saved, err := s.Device.AppStateKeys.GetAppStateSyncKey(ctx, []byte{4}); err != nil || saved != nil {
		t.Fatal("created a zero-time key")
	}
	fp, err := proto.Marshal(zero.KeyData.Fingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.db.Exec(ctx, `INSERT INTO whatsmeow_app_state_sync_keys (jid,key_id,key_data,timestamp,fingerprint) VALUES ($1,$2,$3,0,$4)`, b.self.String(), zero.KeyID.KeyID, zero.KeyData.KeyData, fp); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := b.db.DoTxn(ctx, nil, func(tx context.Context) error { return b.checkKeyShare(tx, event, false) }); err != nil {
			t.Fatal("identical SDK replay", err)
		}
	}
	zero.KeyData.Timestamp = nil
	reject()
	zero.KeyData.Timestamp = proto.Int64(-1)
	reject()
	zero.KeyData.Timestamp = proto.Int64(0)
	zero.KeyData.KeyData[0]++
	reject()
	zero.KeyData.KeyData[0]--
	zero.KeyData.Fingerprint.RawID = proto.Uint32(8)
	reject()
	zero.KeyData.Fingerprint.RawID = proto.Uint32(7)
	zero.KeyID.KeyID = []byte{1}
	zero.KeyData.KeyData = bytes.Repeat([]byte{1}, 32)
	reject()
	share.Keys = []*waE2E.AppStateSyncKey{key(3, 3), key(1, 9)}
	reject()
	for _, id := range []byte{1, 2, 3} {
		saved, err := s.Device.AppStateKeys.GetAppStateSyncKey(ctx, []byte{id})
		if err != nil || id == 3 && saved != nil || id != 3 && (saved == nil || !bytes.Equal(saved.Data, bytes.Repeat([]byte{id}, 32))) {
			t.Fatal("conflict changed stored evidence", err)
		}
	}
}
