package devicestore

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"errors"

	native "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
)

// Unlike handoff, inspection never stops at an invalid
// envelope. A lease or query failure invalidates the scan as a whole.
func (b *Inbox) inspect(ctx context.Context, check func() error, report func(int64, string) error) error {
	var after int64
	for {
		if err := check(); err != nil {
			return err
		}
		var seq int64
		var hash, tag, sealed []byte
		err := b.db.QueryRow(ctx, `SELECT seq,hash,binding,sealed FROM bifrost_inbox WHERE sealed IS NOT NULL AND seq>$1 ORDER BY seq LIMIT 1`, after).Scan(&seq, &hash, &tag, &sealed)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return ErrEvidence
		}
		after = seq
		result, err := b.inspectRow(ctx, hash, tag, sealed)
		if err != nil {
			return err
		}
		if err := report(seq, result); err != nil {
			return err
		}
	}
}

func (b *Inbox) inspectRow(ctx context.Context, hash, tag, sealed []byte) (string, error) {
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
		if r.Isolated || !hmac.Equal(marker.Plaintext, tag) {
			return "marker-conflict", nil
		}
		return "sdk-pending", nil
	}
	if b.peerRequest(e) {
		if marker == nil && !r.Isolated {
			return "missing-marker", nil
		}
		return "peer-request-complete", nil
	}
	if hasDistribution(e) {
		if marker == nil && !r.Isolated {
			return "missing-marker", nil
		}
		if r.completedSetup(e) {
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
	return native.Preview(ctx, e, b.self, b.lid), nil
}
