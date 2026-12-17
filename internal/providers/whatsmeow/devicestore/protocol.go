package devicestore

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"errors"

	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types/events"
)

func standaloneDistribution(kind string, e *events.Message) bool {
	return e.RawMessage == e.Message && wm.IsBufferedDistribution(wm.EventBufferEnvelope{Type: kind, Info: e.Info}, e.RawMessage)
}

// prepareProtocol runs under both leases BEFORE Connect. An interrupted
// decryption may have committed before the SDK ran its protocol handler.
// Finish only SDK-recognized distributions; no network or dispatch.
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
		standalone := standaloneDistribution(r.Envelope.Type, evt)
		if !standalone && (evt.RawMessage != evt.Message || wm.BufferedGroupText(r.Envelope, evt.RawMessage) == nil) {
			continue
		}
		if err = b.db.DoTxn(ctx, nil, func(tx context.Context) error {
			var finishErr error
			if standalone {
				finishErr = wm.RestoreBufferedDistribution(tx, device.SenderKeys, r.Envelope, evt.RawMessage)
			} else {
				finishErr = wm.FinishBufferedGroupText(tx, device, r.Envelope, evt.RawMessage)
			}
			if finishErr != nil {
				return ErrEvidence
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
