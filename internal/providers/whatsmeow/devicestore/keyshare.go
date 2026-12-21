package devicestore

import (
	"bytes"
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"

	native "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// The SDK normally stores these asynchronously. A disconnect after inbox
// commit may interrupt that goroutine. Recover only absent rows in the same
// device transaction as marker completion; never use the SDK's updating upsert.
func (b *Inbox) checkKeyShare(tx context.Context, e *events.Message, live bool) error {
	if !b.ownPeer(e) {
		return ErrEvidence
	}
	share := e.Message.GetProtocolMessage().GetAppStateSyncKeyShare()
	if len(share.GetKeys()) == 0 || len(share.GetKeys()) > 1024 || len(share.ProtoReflect().GetUnknown()) != 0 {
		return ErrEvidence
	}
	// Only the original primary-only, context-free envelope is eligible
	// for interrupted recovery. Other self-device shares are verification-only.
	verifyOnly := live || !native.PrimaryPeer(e, b.self, b.lid) || e.Message.MessageContextInfo != nil
	want := &waE2E.Message{MessageContextInfo: e.Message.MessageContextInfo, ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_APP_STATE_SYNC_KEY_SHARE.Enum(), AppStateSyncKeyShare: share}}
	if !proto.Equal(e.Message, want) {
		return ErrEvidence
	}
	for _, k := range share.Keys {
		id := k.GetKeyID().GetKeyID()
		data := k.GetKeyData()
		fp := data.GetFingerprint()
		if len(id) == 0 || len(id) > 128 || len(data.GetKeyData()) != 32 || data.Timestamp == nil || data.GetTimestamp() < 0 || fp == nil {
			return ErrEvidence
		}
		for _, part := range []proto.Message{k, k.KeyID, data, fp} {
			if len(part.ProtoReflect().GetUnknown()) != 0 {
				return ErrEvidence
			}
		}
		fingerprint, err := proto.Marshal(fp)
		if err != nil || len(fingerprint) == 0 {
			return ErrEvidence
		}
		// Some primary devices explicitly send zero for older keys. A zero
		// timestamp can only confirm a byte-identical SDK row, never create one.
		if !verifyOnly && data.GetTimestamp() > 0 {
			if _, err = b.db.Exec(tx, `INSERT INTO whatsmeow_app_state_sync_keys (jid,key_id,key_data,timestamp,fingerprint)
 VALUES ($1,$2,$3,$4,$5) ON CONFLICT (jid,key_id) DO NOTHING`, b.self.String(), id, data.KeyData, data.GetTimestamp(), fingerprint); err != nil {
				return ErrEvidence
			}
		}
		var saved, storedFP []byte
		var ts int64
		err = b.db.QueryRow(tx, `SELECT key_data,timestamp,fingerprint FROM whatsmeow_app_state_sync_keys WHERE jid=$1 AND key_id=$2 FOR SHARE`, b.self.String(), id).Scan(&saved, &ts, &storedFP)
		if live && errors.Is(err, sql.ErrNoRows) {
			return sql.ErrNoRows
		}
		if err != nil || subtle.ConstantTimeCompare(saved, data.KeyData) != 1 || ts != data.GetTimestamp() || !bytes.Equal(storedFP, fingerprint) {
			return ErrEvidence
		}
	}
	return nil
}
