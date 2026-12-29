package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/postgres/db"
)

// Only a complete, successful lookup can return this disposition. It is
// consumed inside the admission transaction, never at the inbox boundary.
var errAbsentNativeTarget = errors.New("no native or retained update target")

func updateOrigin(row db.Job, key string) bool {
	return row.Dedup == "ow:"+key || identity.NativeUpdateKey(jobFrom(row), key)
}
func enqueueNativeUpdate(ctx context.Context, q *db.Queries, d *identity.Directory, account, session, chat string, u identity.NativeUpdate) (bool, error) {
	if u.Target == "" || u.Target == u.Stanza || !identity.IsPerson(u.Author) {
		return false, delivery.ErrInvalid
	}
	if u.Event != sdk.EventMessageReaction && u.Event != sdk.EventPollVote && d.Canonical(u.Author) != d.Canonical(u.Sender) {
		return false, identity.ErrConflict
	}
	rows, err := q.NativeMessageKeys(ctx, db.NativeMessageKeysParams{AccountID: account, WhatsappChat: chat, Aliases: []string{u.Target}})
	if err != nil {
		return false, err
	}
	if len(rows) == 0 {
		switch u.Event {
		case sdk.EventMessageReaction, sdk.EventMessageEdited, sdk.EventMessageRevoked, sdk.EventPollVote:
		default:
			return false, delivery.ErrUnsupported
		}
		// A newly linked device may receive updates to messages it never
		// received. Consult retained evidence without binding a peer-supplied ID.
		id, known, err := resolveNativeKey(ctx, q, d, db.NativeMessageKey{AccountID: account, WhatsappChat: chat, SenderID: u.Author, FromMe: d.Canonical(u.Author) == u.Self, StanzaID: u.Target}, false)
		if err != nil {
			return false, err
		}
		if !known {
			return false, errAbsentNativeTarget
		}
		// Older confirmed sends may have no inbox key. Their immutable ledger,
		// not the actor's packet, can identify the original. Never bind here.
		send, err := nativeOutbound(ctx, q, account, session, chat, id)
		if err != nil {
			return false, err
		}
		if send == nil {
			// Only reactions support an unbound retained gateway target.
			if u.Event != sdk.EventMessageReaction {
				return false, delivery.ErrIncomplete
			}
			event, err := u.Job(account, session, chat, id)
			if err != nil {
				return false, err
			}
			return enqueueNativeEvent(ctx, q, event)
		}
		if send.key.SenderID != u.Self || send.key.StanzaID != u.Target {
			return false, identity.ErrConflict
		}
		send.key.MessageID = id
		rows = append(rows, send.key)
	}
	if len(rows) != 1 || rows[0].StanzaID != u.Target {
		return false, delivery.ErrIncomplete
	}
	target := rows[0]
	if d.Canonical(target.SenderID) != d.Canonical(u.Author) || target.FromMe != (d.Canonical(u.Author) == u.Self) {
		return false, identity.ErrConflict
	}
	if u.Event == sdk.EventPollVote {
		u.Selected, err = nativeSelection(ctx, q, account, session, chat, target, u.VoteHashes)
		if err != nil {
			return false, err
		}
	}
	event, err := u.Job(account, session, chat, target.MessageID)
	if err != nil {
		return false, err
	}
	return enqueueNativeEvent(ctx, q, event)
}

// A dedup hit still requires evidence matching before acknowledging the inbox.
func insertNativeEvent(ctx context.Context, q *db.Queries, e delivery.Event) (bool, error) {
	_, err := q.Enqueue(ctx, db.EnqueueParams{AccountID: e.AccountID, Dedup: e.Dedup, Stream: e.Stream, Kind: e.Kind, Payload: e.Payload})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Native Status jobs store whole seconds as milliseconds. Never use a new
// envelope time to extend expiry or to replace any original evidence.
func matchNativeStatus(ctx context.Context, q *db.Queries, e delivery.Event) (int64, error) {
	raw, err := q.MatchNativeStatus(ctx, db.MatchNativeStatusParams{AccountID: e.AccountID, Dedup: e.Dedup, Stream: e.Stream, Payload: e.Payload})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, identity.ErrConflict
	}
	if err != nil {
		return 0, err
	}
	var ms int64
	if json.Unmarshal(raw, &ms) != nil || ms <= 0 || ms%1000 != 0 || ms/1000 > identity.MaxNativeStatusSeconds {
		return 0, identity.ErrConflict
	}
	return ms / 1000, nil
}

func enqueueNativeEvent(ctx context.Context, q *db.Queries, e delivery.Event) (bool, error) {
	inserted, err := insertNativeEvent(ctx, q, e)
	if err != nil || inserted {
		return inserted, err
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

// Never display option text supplied by the voter. A missing creation record
// or an unrecognized hash is not a cleared selection.
func nativeSelection(ctx context.Context, q *db.Queries, account, session, chat string, target db.NativeMessageKey, hashes [][32]byte) ([]string, error) {
	id := target.MessageID
	rows, err := q.NativeSourceJobs(ctx, db.NativeSourceJobsParams{AccountID: account, WhatsappChat: chat, MessageID: id})
	if err != nil {
		return nil, err
	}
	var poll *sdk.ChatHistoryPoll
	switch {
	case len(rows) == 1:
		var src struct {
			Data sdk.ChatHistoryMessage `json:"data"`
		}
		if json.Unmarshal(rows[0], &src) != nil || src.Data.ID != id || src.Data.Type != sdk.MsgPoll {
			return nil, delivery.ErrIncomplete
		}
		poll = src.Data.Poll
	case len(rows) == 0 && target.FromMe:
		send, err := nativeOutbound(ctx, q, account, session, chat, id)
		if err != nil {
			return nil, err
		}
		if send == nil || send.key.SenderID != target.SenderID || send.key.StanzaID != target.StanzaID {
			return nil, delivery.ErrIncomplete
		}
		poll = send.poll()
	}
	if poll == nil {
		return nil, delivery.ErrIncomplete
	}
	if !poll.AllowMultipleAnswers && len(hashes) > 1 {
		return nil, delivery.ErrInvalid
	}
	choices := map[[32]byte]string{}
	for _, s := range poll.Options {
		choices[sha256.Sum256([]byte(s))] = s
	}
	selected := make([]string, 0, len(hashes))
	for _, h := range hashes {
		value, ok := choices[h]
		if !ok {
			return nil, identity.ErrConflict
		}
		delete(choices, h)
		selected = append(selected, value)
	}
	return selected, nil
}
