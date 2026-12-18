package devicestore

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"errors"

	native "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// Unlike handoff, inspection never stops at a held conversation or an invalid
// envelope. A lease or query failure invalidates the scan as a whole.
func (b *Inbox) inspect(ctx context.Context, check func() error, report func(int64, string) error) error {
	scan := &inboxScan{held: make(map[types.JID]bool)}
	for {
		if err := check(); err != nil {
			return err
		}
		var seq int64
		var hash, tag, sealed []byte
		err := b.db.QueryRow(ctx, `SELECT seq,hash,binding,sealed FROM bifrost_inbox WHERE sealed IS NOT NULL AND seq>$1 ORDER BY seq LIMIT 1`, scan.after).Scan(&seq, &hash, &tag, &sealed)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return ErrEvidence
		}
		scan.after = seq
		result, err := b.inspectRow(ctx, scan, hash, tag, sealed)
		if err != nil {
			return err
		}
		if err := report(seq, result); err != nil {
			return err
		}
	}
}

func (b *Inbox) inspectRow(ctx context.Context, scan *inboxScan, hash, tag, sealed []byte) (string, error) {
	if len(hash) != 32 {
		return "invalid-hash", nil
	}
	h := [32]byte(hash)
	r, err := b.open(h, tag, sealed)
	if err != nil {
		return "invalid-envelope", nil
	}
	e, err := r.event()
	if err != nil {
		return "invalid-encoding", nil
	}
	marker, err := b.EventBuffer.GetBufferedEvent(ctx, h)
	if err != nil {
		return "", ErrEvidence
	}
	if marker != nil && marker.Plaintext != nil {
		if !hmac.Equal(marker.Plaintext, tag) {
			return "marker-conflict", nil
		}
		return "sdk-pending", nil
	}
	if hasDistribution(e) {
		if marker == nil {
			return "missing-marker", nil
		}
		if standaloneDistribution(r.Envelope.Type, e) {
			return "setup-complete", nil
		}
		e = r.completedContent(e)
		if e == nil {
			return "invalid-distribution", nil
		}
	}
	if e.Message.GetProtocolMessage().GetAppStateSyncKeyShare() != nil || b.pendingSync(e) {
		return "protocol-review", nil
	}
	result := native.Preview(ctx, e, b.self, b.lid)
	if result == "hold" {
		scan.hold(e.Info, true)
	} else if e.Info.Category != "peer" && scan.hold(e.Info, false) && result == "validated" {
		return "behind-hold", nil
	}
	return result, nil
}
