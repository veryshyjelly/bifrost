package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/postgres/db"
)

func (l *RuntimeLease) NativeQuote(ctx context.Context, session, chat, id string) (identity.NativeTarget, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var result identity.NativeTarget
	if l.closed {
		return result, delivery.ErrLocalRetry
	}
	q := db.New(l.conn)
	send, err := referencedSend(ctx, q, l.account, session, chat, id)
	if err != nil {
		return result, err
	}
	if send != nil {
		latest, err := q.LatestMessageEdit(ctx, db.LatestMessageEditParams{AccountID: l.account, WhatsappChat: chat, MessageID: id})
		if err == nil && latest.JobID > 0 {
			send.request.Text = latest.Body
		} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return result, delivery.ErrLocalRetry
		}
		return send.quote(session)
	}
	rows, err := q.NativeTextTarget(ctx, db.NativeTextTargetParams{AccountID: l.account, WhatsappChat: chat, MessageID: id})
	if err != nil {
		return result, delivery.ErrLocalRetry
	}
	if len(rows) != 1 {
		return result, delivery.ErrIncomplete
	}
	r := rows[0]
	var s identity.Source
	if json.Unmarshal(r.Payload, &s) != nil || s.ChatID != chat || s.MessageID != id {
		return result, delivery.ErrIncomplete
	}
	result = identity.NativeTarget{Stanza: r.StanzaID, Sender: r.SenderID, Body: s.Body}
	if s.Body != "" {
		return result, nil
	}
	if !strings.HasPrefix(r.Dedup, "wm:") || r.Stream != "wa:"+chat {
		return identity.NativeTarget{}, delivery.ErrIncomplete
	}
	source, err := identity.DecodeSource(delivery.Job{Event: delivery.Event{AccountID: l.account, Kind: r.Kind, Dedup: r.Dedup, Stream: r.Stream, Payload: r.SourceJob}})
	m := source.Message
	if err != nil || m.ID != id || m.ChatID != s.RawChatID || m.From != m.Author || !identity.IsPerson(m.From) || s.SenderID != r.SenderID || s.Own != r.FromMe || m.FromMe != r.FromMe || m.Body != "" {
		return identity.NativeTarget{}, delivery.ErrIncomplete
	}
	if m.From != r.SenderID {
		d, err := directory(ctx, db.New(l.conn), l.account)
		if err != nil {
			return identity.NativeTarget{}, delivery.ErrLocalRetry
		}
		if d.Canonical(m.From) != d.Canonical(r.SenderID) {
			return identity.NativeTarget{}, identity.ErrConflict
		}
	}
	result.Session, result.Kind, result.Media, result.Location, result.Poll = source.SessionID, m.Type, m.Media, m.Location, m.Poll
	return result, nil
}
func (l *RuntimeLease) NativeUnread(ctx context.Context, chat string) ([]identity.NativeTarget, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil, delivery.ErrLocalRetry
	}
	rows, err := db.New(l.conn).NativeReadTargets(ctx, db.NativeReadTargetsParams{AccountID: l.account, WhatsappChat: chat})
	if err != nil {
		return nil, delivery.ErrLocalRetry
	}
	result := make([]identity.NativeTarget, len(rows))
	for i, row := range rows {
		result[i] = identity.NativeTarget{Stanza: row.StanzaID, Sender: row.SenderID}
	}
	return result, nil
}
func (l *RuntimeLease) ConfirmNativeRead(ctx context.Context, chat string, ids []string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return ErrRuntimeLeaseLost
	}
	return db.New(l.conn).ConfirmNativeRead(ctx, db.ConfirmNativeReadParams{AccountID: l.account, WhatsappChat: chat, Ids: ids})
}

// NativeInteraction accepts the retained ID, not a peer-supplied stanza alias.
// Never infer ownership by splitting an OpenWA message ID.
func (l *RuntimeLease) NativeInteraction(ctx context.Context, session, chat, id string) (identity.NativeInteraction, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var zero identity.NativeInteraction
	if l.closed {
		return zero, ErrRuntimeLeaseLost
	}
	q := db.New(l.conn)
	send, err := referencedSend(ctx, q, l.account, session, chat, id)
	if err != nil {
		return zero, err
	}
	if send != nil {
		return identity.NativeInteraction{Stanza: send.key.StanzaID, Sender: send.key.SenderID, Own: true, Kind: send.request.Kind}, nil
	}
	rows, err := q.NativeMessageKeys(ctx, db.NativeMessageKeysParams{AccountID: l.account, WhatsappChat: chat, Aliases: []string{id}})
	if err != nil {
		return zero, delivery.ErrLocalRetry
	}
	if len(rows) != 1 || rows[0].MessageID != id {
		return zero, delivery.ErrIncomplete
	}
	k := rows[0]
	return identity.NativeInteraction{Stanza: k.StanzaID, Sender: k.SenderID, Own: k.FromMe}, nil
}
