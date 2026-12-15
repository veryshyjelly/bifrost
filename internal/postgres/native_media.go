package postgres

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/postgres/db"
	"github.com/veryshyjelly/bifrost/internal/statuses"
)

func (l *RuntimeLease) EnableNativeMedia(ctx context.Context, fp, key [32]byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return ErrRuntimeLeaseLost
	}
	q := db.New(l.conn)
	pin, err := q.NativeDeviceFingerprint(ctx, l.account)
	if err != nil || fp == [32]byte{} || !bytes.Equal(pin, fp[:]) {
		return ErrDeviceBinding
	}
	saved, err := q.Identity(ctx)
	sum := sha256.Sum256(key[:])
	if err != nil || key == [32]byte{} || saved.AccountID != l.account || saved.KeyFingerprint != hex.EncodeToString(sum[:]) {
		return ErrEncryptionKey
	}
	k, err := hkdf.Key(sha256.New, key[:], fp[:], "bifrost:media:v1:"+l.account, 32)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return err
	}
	l.media, err = cipher.NewGCMWithRandomNonce(block)
	return err
}

func (l *RuntimeLease) AdmitNativeMedia(ctx context.Context, fp [32]byte, session string, n identity.NativeText, m identity.NativeMedia) (bool, error) {
	if m.Sender != n.Sender || m.Posted != n.Timestamp || !m.Valid() && !(n.Chat == statuses.ChatID && m.OmittedStatus()) {
		return false, delivery.ErrInvalid
	}
	var u *identity.NativeUpdate
	if n.Chat == statuses.ChatID {
		if m.StatusType() == "" {
			return false, delivery.ErrUnsupported
		}
		u = &identity.NativeUpdate{NativeText: n, Event: sdk.EventStatusReceived, StatusMedia: m.StatusType(), StatusMediaOmitted: m.OmittedStatus()}
		if u.StatusMediaOmitted {
			return l.admitNativeSource(ctx, fp, session, identity.NativeStructured{NativeText: n, Kind: m.Kind}, u, nil)
		}
	}
	return l.admitNativeSource(ctx, fp, session, identity.NativeStructured{NativeText: n, Kind: m.Kind}, u, &m)
}

func (l *RuntimeLease) saveMedia(ctx context.Context, q *db.Queries, session, chat, id string, m identity.NativeMedia, replay bool) error {
	if l.media == nil {
		return ErrDeviceBinding
	}
	scope := db.LoadNativeMediaParams{AccountID: l.account, SessionID: session, WhatsappChat: chat, MessageID: id}
	aad, _ := json.Marshal(scope)
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if replay {
		sealed, err := q.LoadNativeMedia(ctx, scope)
		if err != nil {
			return err
		}
		prior, err := l.media.Open(nil, nil, sealed, aad)
		if err != nil || !bytes.Equal(prior, raw) {
			return identity.ErrConflict
		}
		return nil
	}
	count, err := q.SaveNativeMedia(ctx, db.SaveNativeMediaParams{AccountID: l.account, SessionID: session, WhatsappChat: chat, MessageID: id, Sealed: l.media.Seal(nil, nil, raw, aad)})
	if err != nil {
		return err
	}
	if count != 1 {
		return identity.ErrConflict
	}
	return nil
}

func (l *RuntimeLease) NativeMedia(ctx context.Context, session, chat, id string) (identity.NativeMedia, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var m identity.NativeMedia
	if l.closed || l.media == nil {
		return m, false, ErrRuntimeLeaseLost
	}
	scope := db.LoadNativeMediaParams{AccountID: l.account, SessionID: session, WhatsappChat: chat, MessageID: id}
	sealed, err := db.New(l.conn).LoadNativeMedia(ctx, scope)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, false, nil
	}
	if err != nil {
		return m, false, err
	}
	aad, _ := json.Marshal(scope)
	raw, err := l.media.Open(nil, nil, sealed, aad)
	if err != nil || json.Unmarshal(raw, &m) != nil || !m.Valid() {
		return identity.NativeMedia{}, false, identity.ErrConflict
	}
	return m, true, nil
}
