package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
)

// VerifyIdentity requires a prepared account. Unlike InitializeIdentity it
// cannot accidentally bind an empty bridge database during device pairing.
func (s *Store) VerifyIdentity(ctx context.Context, account string, key [32]byte) error {
	saved, err := s.queries.Identity(ctx)
	if err != nil {
		return err
	}
	if account == "" || saved.AccountID != account {
		return ErrIdentityConflict
	}
	fp := sha256.Sum256(key[:])
	if saved.KeyFingerprint != hex.EncodeToString(fp[:]) {
		return ErrEncryptionKey
	}
	return nil
}
