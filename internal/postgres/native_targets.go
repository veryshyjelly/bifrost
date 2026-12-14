package postgres

import (
	"context"
	"encoding/json"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/postgres/db"
)

func (l *RuntimeLease) NativeQuote(ctx context.Context, chat, id string) (identity.NativeTarget, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var result identity.NativeTarget
	if l.closed {
		return result, delivery.ErrLocalRetry
	}
	rows, err := db.New(l.conn).NativeTextTarget(ctx, db.NativeTextTargetParams{AccountID: l.account, WhatsappChat: chat, MessageID: id})
	if err != nil {
		return result, delivery.ErrLocalRetry
	}
	if len(rows) != 1 {
		return result, delivery.ErrIncomplete
	}
	r := rows[0]
	var s identity.Source
	if json.Unmarshal(r.Payload, &s) != nil || s.ChatID != chat || s.MessageID != id || s.Body == "" {
		return result, delivery.ErrIncomplete
	}
	return identity.NativeTarget{Stanza: r.StanzaID, Sender: r.SenderID, Body: s.Body}, nil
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
func (l *RuntimeLease) NativeInteraction(ctx context.Context, chat, id string) (identity.NativeInteraction, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var zero identity.NativeInteraction
	if l.closed {
		return zero, ErrRuntimeLeaseLost
	}
	rows, err := db.New(l.conn).NativeMessageKeys(ctx, db.NativeMessageKeysParams{AccountID: l.account, WhatsappChat: chat, Aliases: []string{id}})
	if err != nil {
		return zero, delivery.ErrLocalRetry
	}
	if len(rows) != 1 || rows[0].MessageID != id {
		return zero, delivery.ErrIncomplete
	}
	k := rows[0]
	return identity.NativeInteraction{Stanza: k.StanzaID, Sender: k.SenderID, Own: k.FromMe}, nil
}
