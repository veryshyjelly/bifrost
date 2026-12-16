package devicestore

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"errors"

	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// Only the standalone, pairwise group setup child is transport-only. Never
// acknowledge an accompanying chat payload, wrapper or unknown field here.
func standaloneDistribution(kind string, e *events.Message) bool {
	i, m := e.Info, e.Message
	k := m.GetSenderKeyDistributionMessage()
	if k == nil || (kind != "pkmsg" && kind != "msg") || i.Edit != "" || e.RawMessage != m {
		return false
	}
	if !i.IsGroup || (i.Chat.Server != types.GroupServer && i.Chat != types.StatusBroadcastJID) || k.GetGroupID() != i.Chat.String() {
		return false
	}
	if len(k.GetAxolotlSenderKeyDistributionMessage()) == 0 || len(k.ProtoReflect().GetUnknown()) != 0 {
		return false
	}
	want := &waE2E.Message{SenderKeyDistributionMessage: k}
	if c := m.MessageContextInfo; c != nil {
		want.MessageContextInfo = &waE2E.MessageContextInfo{DeviceListMetadata: c.DeviceListMetadata, DeviceListMetadataVersion: c.DeviceListMetadataVersion}
	}
	return proto.Equal(m, want)
}

// prepareProtocol runs under both leases BEFORE Connect. An interrupted
// decryption may have committed before the SDK ran its protocol handler.
// Replay only unfinished standalone distributions; no network or dispatch.
func (b *Inbox) prepareProtocol(ctx context.Context, device *store.Device) error {
	var cutoff int64
	if err := b.db.QueryRow(ctx, `SELECT coalesce(max(seq),0) FROM bifrost_inbox`).Scan(&cutoff); err != nil {
		return ErrEvidence
	}
	b.liveAfter = &cutoff
	var seq int64
	for {
		var hash, tag, sealed []byte
		err := b.db.QueryRow(ctx, `SELECT seq,hash,binding,sealed FROM bifrost_inbox WHERE sealed IS NOT NULL AND seq>$1 AND seq<=$2 ORDER BY seq LIMIT 1`, seq, cutoff).Scan(&seq, &hash, &tag, &sealed)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil || len(hash) != 32 {
			return ErrEvidence
		}
		h := [32]byte(hash)
		marker, err := b.EventBuffer.GetBufferedEvent(ctx, h)
		if err != nil {
			return ErrEvidence
		}
		if marker == nil || marker.Plaintext == nil {
			continue
		}
		if !hmac.Equal(marker.Plaintext, tag) {
			return ErrEvidence
		}
		r, err := b.open(h, tag, sealed)
		if err != nil {
			return err
		}
		evt, err := r.event()
		if err != nil {
			return err
		}
		if !standaloneDistribution(r.Envelope.Type, evt) {
			continue
		}
		if err = b.db.DoTxn(ctx, nil, func(tx context.Context) error {
			if err := replayDistribution(tx, device.SenderKeys, evt); err != nil {
				return err
			}
			if err := b.EventBuffer.ClearBufferedEventPlaintext(tx, h); err != nil {
				return ErrEvidence
			}
			return context.Cause(b.owned)
		}); err != nil {
			return ErrInboxBlocked
		}
	}
}

// whatsmeow logs handler failures instead of returning them. Require a
// successful SDK store write, and refuse replay over any existing session.
// The offline client has no other stores or transport capabilities in use.
type recoveryStore struct {
	store.SenderKeyStore
	written bool
}

func (s *recoveryStore) PutSenderKey(ctx context.Context, chat, sender string, data []byte) error {
	old, err := s.GetSenderKey(ctx, chat, sender)
	if err != nil || old != nil {
		return ErrEvidence
	}
	if err = s.SenderKeyStore.PutSenderKey(ctx, chat, sender, data); err != nil {
		return err
	}
	s.written = true
	return nil
}
func replayDistribution(ctx context.Context, keys store.SenderKeyStore, e *events.Message) error {
	isolated := &recoveryStore{SenderKeyStore: keys}
	client := wm.NewClient(&store.Device{SenderKeys: isolated}, nil)
	if !client.DangerousInternals().ProcessProtocolParts(ctx, &e.Info, e.Message) || !isolated.written {
		return ErrEvidence
	}
	return nil
}
