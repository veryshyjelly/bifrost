package postgres

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/postgres/db"
	"github.com/veryshyjelly/bifrost/internal/statuses"
)

// AdmitNativeText uses the actual owning connection. A lost commit reply
// requires a replay of the same source, not a second provider operation.
// The caller must pass the generation context and verified device pin.
func (l *RuntimeLease) AdmitNativeText(ctx context.Context, fp [32]byte, session string, n identity.NativeText) (bool, error) {
	if n.Body == "" {
		return false, delivery.ErrInvalid
	}
	return l.admitNativeSource(ctx, fp, session, identity.NativeStructured{NativeText: n, Kind: sdk.MsgText}, nil, nil)
}
func (l *RuntimeLease) AdmitNativeStructured(ctx context.Context, fp [32]byte, session string, n identity.NativeStructured) (bool, error) {
	if !n.Valid() {
		return false, delivery.ErrInvalid
	}
	return l.admitNativeSource(ctx, fp, session, n, nil, nil)
}
func (l *RuntimeLease) AdmitNativeUpdate(ctx context.Context, fp [32]byte, session string, u identity.NativeUpdate) (bool, error) {
	if u.StatusMedia != "" {
		return false, delivery.ErrInvalid
	}
	return l.admitNativeSource(ctx, fp, session, identity.NativeStructured{NativeText: u.NativeText}, &u, nil)
}
func (l *RuntimeLease) admitNativeSource(ctx context.Context, fp [32]byte, session string, n identity.NativeStructured, u *identity.NativeUpdate, media *identity.NativeMedia) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || ctx.Err() != nil {
		return false, ErrRuntimeLeaseLost
	}
	status := u != nil && u.Event == sdk.EventStatusReceived && n.Chat == statuses.ChatID
	if session == "" || n.Stanza == "" || n.Timestamp <= 0 || n.Own != (n.Sender == n.Self) || !identity.IsPerson(n.Sender) || (!status && !identity.IsPerson(n.Chat) && !strings.HasSuffix(n.Chat, "@g.us")) {
		return false, delivery.ErrInvalid
	}
	if self, ok := identity.PhoneID(identity.Local(n.Self)); !ok || self != n.Self {
		return false, identity.ErrConflict
	}
	tx, err := l.conn.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer rollback(tx)
	q := db.New(tx)
	saved, err := q.NativeDeviceFingerprint(ctx, l.account)
	if err != nil || len(saved) != 32 || fp == [32]byte{} || [32]byte(saved) != fp {
		return false, ErrDeviceBinding
	}
	if err = q.LockQueueTopology(ctx); err != nil {
		return false, err
	}
	if err = q.LockContactDirectory(ctx, l.account); err != nil {
		return false, err
	}
	self, err := q.SaveSelfIdentity(ctx, db.SaveSelfIdentityParams{AccountID: l.account, PersonID: n.Self})
	if err != nil {
		return false, err
	}
	if self != n.Self {
		return false, identity.ErrConflict
	}
	if n.SenderPhone != "" {
		phone, ok := identity.PhoneID(n.SenderPhone)
		if !ok || !strings.HasSuffix(n.Sender, "@lid") || n.Own || phone == self {
			return false, identity.ErrConflict
		}
		got, err := q.SaveContactAlias(ctx, db.SaveContactAliasParams{AccountID: l.account, Alias: n.Sender, Canonical: phone})
		if err != nil {
			return false, err
		}
		if got != phone {
			return false, identity.ErrConflict
		}
	}
	d, err := directory(ctx, q, l.account)
	if err != nil {
		return false, err
	}
	if (d.Canonical(n.Sender) == self) != n.Own {
		return false, identity.ErrConflict
	}
	if status {
		event, err := u.Job(l.account, session, statuses.ChatID, n.Stanza)
		if err != nil {
			return false, err
		}
		inserted, err := insertNativeEvent(ctx, q, event)
		if err != nil {
			return false, err
		}
		posted := n.Timestamp
		if !inserted {
			posted, err = matchNativeStatus(ctx, q, event)
			if err != nil {
				return false, err
			}
		}
		if media != nil {
			descriptor := *media
			descriptor.Posted = posted
			if err = l.saveMedia(ctx, q, session, n.Chat, n.Stanza, descriptor, !inserted); err != nil {
				return false, err
			}
		}
		return inserted, tx.Commit(ctx)
	}
	chat, err := conversationKey(ctx, q, l.account, n.Chat, d)
	if err != nil {
		return false, err
	}
	if u != nil {
		inserted, err := enqueueNativeUpdate(ctx, q, d, l.account, session, chat, *u)
		if err == errAbsentNativeTarget {
			// No job, binding, alias or incidental directory changes. Do not
			// acknowledge if the transaction cannot be cleanly closed.
			return false, tx.Rollback(ctx)
		}
		if err != nil {
			return false, err
		}
		return inserted, tx.Commit(ctx)
	}
	key := db.NativeMessageKey{AccountID: l.account, WhatsappChat: chat, SenderID: n.Sender, FromMe: n.Own, StanzaID: n.Stanza}
	id, seen, err := bindNativeKey(ctx, q, d, key)
	if err != nil {
		return false, err
	}
	m := sdk.ChatHistoryMessage{ID: id, ChatID: n.Chat, From: n.Sender, Author: n.Sender, FromMe: n.Own, IsGroup: strings.HasSuffix(n.Chat, "@g.us"), Body: n.Body, Timestamp: n.Timestamp, Type: n.Kind, Location: n.Location, Poll: n.Poll, MentionedIDs: n.Mentions}
	if media != nil {
		m.Media = &media.Metadata
	}
	if !n.Own && n.Name != "" {
		m.Contact = &sdk.MessageContact{PushName: n.Name}
	}
	if seen {
		rows, err := q.NativeSourceJobs(ctx, db.NativeSourceJobsParams{AccountID: l.account, WhatsappChat: chat, MessageID: id})
		if err != nil {
			return false, err
		}
		// A mapped own echo or retained gateway copy has no native source job.
		if len(rows) > 1 {
			return false, identity.ErrConflict
		}
		if len(rows) == 1 {
			var saved struct {
				Session string                 `json:"sessionId"`
				Data    sdk.ChatHistoryMessage `json:"data"`
			}
			if json.Unmarshal(rows[0], &saved) != nil || saved.Session != session || saved.Data.Timestamp <= 0 {
				return false, identity.ErrConflict
			}
			// A formerly unknown quote must not pick up a binding learned later.
			if saved.Data.QuotedMessage != nil {
				if n.Quote == "" {
					return false, identity.ErrConflict
				}
				key.SenderID = n.QuoteSender
				key.StanzaID = n.Quote
				key.FromMe = d.Canonical(n.QuoteSender) == self
				quoted, known, err := resolveNativeKey(ctx, q, d, key, false)
				if err != nil {
					return false, err
				}
				if !known || quoted != saved.Data.QuotedMessage.ID {
					return false, identity.ErrConflict
				}
				m.QuotedMessage = saved.Data.QuotedMessage
			}
			// A second envelope for the same stanza can carry a new time.
			// Compare using the first admission time, never rewriting it or
			// relaxing the source, author, quote or content checks.
			m.Timestamp = saved.Data.Timestamp
			if !reflect.DeepEqual(saved.Data, m) {
				return false, identity.ErrConflict
			}
			if media != nil {
				// Posted was copied from the same envelope. Check the sealed
				// descriptor byte-for-byte at the original admission time.
				replay := *media
				replay.Posted = saved.Data.Timestamp
				if err = l.saveMedia(ctx, q, session, n.Chat, id, replay, true); err != nil {
					return false, err
				}
			}
		}
		return false, tx.Commit(ctx)
	}
	if n.Quote != "" {
		if n.Quote == n.Stanza {
			return false, identity.ErrConflict
		}
		key.SenderID = n.QuoteSender
		key.StanzaID = n.Quote
		key.FromMe = d.Canonical(n.QuoteSender) == self
		quoted, known, err := resolveNativeKey(ctx, q, d, key, false)
		if err != nil {
			return false, err
		}
		if known {
			m.QuotedMessage = &sdk.QuotedMessage{ID: quoted}
		}
	}
	if media != nil {
		if err = l.saveMedia(ctx, q, session, n.Chat, id, *media, false); err != nil {
			return false, err
		}
	}
	source, err := prepareSource(ctx, q, l.account, m)
	if err != nil {
		return false, err
	}
	if source.ChatID != chat {
		return false, identity.ErrConflict
	}
	e, err := identity.NativeSourceEvent(l.account, session, chat, m)
	if err != nil {
		return false, err
	}
	job, err := q.Enqueue(ctx, db.EnqueueParams{AccountID: l.account, Dedup: e.Dedup, Stream: e.Stream, Kind: e.Kind, Payload: e.Payload})
	if err != nil {
		return false, err
	}
	raw, err := json.Marshal(source)
	if err != nil {
		return false, err
	}
	if err = q.SaveWhatsAppSource(ctx, db.SaveWhatsAppSourceParams{AccountID: l.account, JobID: job, WhatsappChat: chat, Payload: raw}); err != nil {
		return false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}
