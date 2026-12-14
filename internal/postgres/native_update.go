package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/postgres/db"
)

func updateOrigin(row db.Job, key string) bool {
	return row.Dedup == "ow:"+key || identity.NativeUpdateKey(jobFrom(row), key)
}
func enqueueNativeUpdate(ctx context.Context, q *db.Queries, d *identity.Directory, account, session, chat string, u identity.NativeUpdate) (bool, error) {
	if u.Target == "" || u.Target == u.Stanza || !identity.IsPerson(u.Author) {
		return false, delivery.ErrInvalid
	}
	if u.Event != sdk.EventMessageReaction && d.Canonical(u.Author) != d.Canonical(u.Sender) {
		return false, identity.ErrConflict
	}
	rows, err := q.NativeMessageKeys(ctx, db.NativeMessageKeysParams{AccountID: account, WhatsappChat: chat, Aliases: []string{u.Target}})
	if err != nil {
		return false, err
	}
	if len(rows) != 1 || rows[0].StanzaID != u.Target {
		return false, delivery.ErrIncomplete
	}
	target := rows[0]
	if d.Canonical(target.SenderID) != d.Canonical(u.Author) || target.FromMe != (d.Canonical(u.Author) == u.Self) {
		return false, identity.ErrConflict
	}
	event, err := u.Job(account, session, chat, target.MessageID)
	if err != nil {
		return false, err
	}
	return enqueueNativeEvent(ctx, q, event)
}
func enqueueNativeEvent(ctx context.Context, q *db.Queries, e delivery.Event) (bool, error) {
	_, err := q.Enqueue(ctx, db.EnqueueParams{AccountID: e.AccountID, Dedup: e.Dedup, Stream: e.Stream, Kind: e.Kind, Payload: e.Payload})
	if !errors.Is(err, pgx.ErrNoRows) {
		return err == nil, err
	}
	same, err := q.MatchNativeJob(ctx, db.MatchNativeJobParams{AccountID: e.AccountID, Dedup: e.Dedup, Stream: e.Stream, Payload: e.Payload})
	if err != nil {
		return false, err
	}
	if !same {
		return false, identity.ErrConflict
	}
	return false, nil
}
