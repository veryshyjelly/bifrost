package postgres

import (
	"context"
	"encoding/json"
	"errors"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/postgres/db"
	"github.com/veryshyjelly/bifrost/internal/relay"
)

// WithNativeSender returns a generation-local view over the existing pool.
// Do not enable native writes on the gateway, diagnostics or a later generation.
// The caller supplies the identity from the authenticated session, never a peer.
func (s *Store) WithNativeSender(account, session, self string) *Store {
	view := *s
	view.nativeSender = &nativeSender{account, session, self}
	return &view
}

type nativeSender struct{ account, session, self string }

type confirmedNativeSend struct {
	key     db.NativeMessageKey
	request relay.WhatsAppRequest
}

// nativeOutbound validates original ledger evidence for both new sends and
// pre-upgrade mappings. Never split a gateway identifier or use a peer's key.
func nativeOutbound(ctx context.Context, q *db.Queries, account, session, chat, id string) (*confirmedNativeSend, error) {
	rows, err := q.NativeOutboundEvidence(ctx, db.NativeOutboundEvidenceParams{AccountID: account, WhatsappChat: chat, WhatsappMessageID: id})
	if err != nil {
		return nil, delivery.ErrLocalRetry
	}
	if len(rows) == 0 {
		return nil, nil
	}
	if len(rows) != 1 {
		return nil, identity.ErrConflict
	}
	r := rows[0]
	// Older gateway mappings may still use an independent inbox binding.
	// Never let a stored raw key override a mismatched native send, even
	// after an echo. The ID shape can only reject evidence, never establish it.
	if !identity.NativeSendFormat(id) {
		return nil, nil
	}
	if session == "" || !r.EffectKey.Valid || identity.NativeSendID(session, relay.ProviderKey(r.EffectKey.String)) != id {
		return nil, delivery.ErrIncomplete
	}
	var p relay.Plan
	var ack sdk.MessageResponse
	if !r.Confirmed || json.Unmarshal(r.Plan, &p) != nil || json.Unmarshal(r.Result, &ack) != nil || ack.MessageID != id || r.PairedSeconds <= 0 || ack.Timestamp < r.PairedSeconds {
		return nil, delivery.ErrIncomplete
	}
	if p.Direction != "out" || p.WhatsAppChat != chat || p.BotID != r.BotID || p.TelegramChat != r.TelegramChatID || p.TelegramMessage != r.TelegramMessageID || p.ThreadID != r.ThreadID || r.Scope != relayScope(r.BotID, r.TelegramChatID) {
		return nil, identity.ErrConflict
	}
	effect, _, err := p.FrozenRequest(0)
	if err != nil || effect != r.EffectKey.String || p.Key != r.PlanKey.String || p.Prefix != p.Key || p.Key != relay.OutgoingKey(r.BotID, r.TelegramChatID, r.TelegramMessageID) {
		return nil, identity.ErrConflict
	}
	req := p.Outgoing
	if p.UseOutgoingFallback {
		req = p.OutgoingFallback
	}
	self, valid := identity.PhoneID(identity.Local(r.PersonID.String))
	if !valid || self != r.PersonID.String || req.ChatID != chat {
		return nil, identity.ErrConflict
	}
	key := db.NativeMessageKey{AccountID: account, WhatsappChat: chat, StanzaID: id, SenderID: self, FromMe: true}
	return &confirmedNativeSend{key: key, request: *req}, nil
}

// Verify aliases and contrary evidence even if a raw key already exists.
// Lookups never bind from caller-supplied IDs or modify the original send.
func (s *confirmedNativeSend) verify(ctx context.Context, q *db.Queries, bind bool) error {
	aliases, err := q.NativeSendAliases(ctx, db.NativeSendAliasesParams{AccountID: s.key.AccountID, Chat: s.key.WhatsappChat, Sender: s.key.SenderID})
	if err != nil {
		return delivery.ErrLocalRetry
	}
	a := make([]identity.Alias, len(aliases))
	for i, row := range aliases {
		a[i] = identity.Alias{ID: row.Alias, Canonical: row.Canonical}
	}
	d, err := identity.New(a, nil, nil, nil)
	if err != nil {
		return err
	}
	bound, seen, err := resolveNativeKey(ctx, q, d, s.key, bind)
	if err != nil {
		if errors.Is(err, identity.ErrConflict) || errors.Is(err, delivery.ErrInvalid) {
			return err
		}
		return delivery.ErrLocalRetry
	}
	if !seen || bound != s.key.StanzaID {
		return identity.ErrConflict
	}
	return nil
}

// Called in the same fenced transaction as the mapping, including receipt
// reconciliation after restart. No provider calls or receipt rewrites here.
func (n *nativeSender) bind(ctx context.Context, q *db.Queries, account, chat, id string) error {
	phone, valid := identity.PhoneID(identity.Local(n.self))
	if !valid || phone != n.self || n.account != account || n.session == "" {
		return identity.ErrConflict
	}
	if err := q.LockContactDirectory(ctx, account); err != nil {
		return err
	}
	self, err := q.SaveSelfIdentity(ctx, db.SaveSelfIdentityParams{AccountID: account, PersonID: n.self})
	if err != nil {
		return err
	}
	if self != n.self {
		return identity.ErrConflict
	}
	send, err := nativeOutbound(ctx, q, account, n.session, chat, id)
	if err != nil {
		return err
	}
	if send == nil {
		return delivery.ErrIncomplete
	}
	return send.verify(ctx, q, true)
}

// referencedSend is used only on the account-owning connection. In particular,
// an older mapping without an echo may be used without a backfill or a write.
func referencedSend(ctx context.Context, q *db.Queries, account, session, chat, id string) (*confirmedNativeSend, error) {
	send, err := nativeOutbound(ctx, q, account, session, chat, id)
	if err != nil || send == nil {
		return nil, err
	}
	if err := send.verify(ctx, q, false); err != nil {
		return nil, err
	}
	return send, nil
}

// quote builds preview metadata from the selected request, not the Telegram
// source or the (possibly expired) file. No media bytes or poll secrets.
func (s *confirmedNativeSend) quote(session string) (identity.NativeTarget, error) {
	r := s.request
	t := identity.NativeTarget{Stanza: s.key.StanzaID, Sender: s.key.SenderID, Session: session, Body: r.Text}
	switch r.Kind {
	case "":
		t.Kind = sdk.MsgText
		if t.Body == "" {
			return identity.NativeTarget{}, delivery.ErrIncomplete
		}
	case "photo", "video", "document", "sticker", "audio", "voice":
		if r.Asset == nil || r.Asset.Size <= 0 || r.Asset.MIME == "" {
			return identity.NativeTarget{}, delivery.ErrIncomplete
		}
		t.Kind = map[string]sdk.MessageType{"photo": sdk.MsgImage, "video": sdk.MsgVideo, "document": sdk.MsgDocument, "sticker": sdk.MsgSticker, "audio": sdk.MsgAudio, "voice": sdk.MsgVoice}[r.Kind]
		t.Media = &sdk.ChatHistoryMedia{Mimetype: r.Asset.MIME, Filename: r.Asset.Name, SizeBytes: r.Asset.Size}
	case "location":
		if r.Location == nil || r.Location.ChatID != r.ChatID {
			return identity.NativeTarget{}, delivery.ErrIncomplete
		}
		t.Kind = sdk.MsgLocation
		t.Location = &sdk.MessageLocation{Latitude: r.Location.Latitude, Longitude: r.Location.Longitude}
	case "poll":
		t.Kind, t.Poll = sdk.MsgPoll, s.poll()
		if t.Poll == nil {
			return identity.NativeTarget{}, delivery.ErrIncomplete
		}
	case "contact":
		if r.Contact == nil || r.Contact.ChatID != r.ChatID {
			return identity.NativeTarget{}, delivery.ErrIncomplete
		}
		t.Kind = sdk.MsgContact
		t.Body = r.Contact.ContactName
		if t.Body == "" {
			t.Body = r.Contact.ContactNumber
		}
	default:
		return identity.NativeTarget{}, delivery.ErrUnsupported
	}
	return t, nil
}

// A vote refers to the frozen creation options, never voter-supplied text.
func (s *confirmedNativeSend) poll() *sdk.ChatHistoryPoll {
	p := s.request.Poll
	if s.request.Kind != "poll" || p == nil || p.ChatID != s.key.WhatsappChat {
		return nil
	}
	return &sdk.ChatHistoryPoll{Name: p.Name, Options: p.Options, AllowMultipleAnswers: p.AllowMultipleAnswers != nil && *p.AllowMultipleAnswers}
}

// CanRetryNative is read-only on the account-owning connection. An early
// request can race the worker committing its effect, mapping and completion.
// Never authorize from the SDK cache, a raw inbox key or an echo alone.
func (l *RuntimeLease) CanRetryNative(ctx context.Context, fp [32]byte, ack identity.NativeSendReceipt) (bool, error) {
	if fp == [32]byte{} || ack.Session == "" || ack.Timestamp <= 0 || !identity.NativeSendFormat(ack.Stanza) ||
		!identity.IsPerson(ack.Chat) || identity.Normalize(ack.Chat) != ack.Chat || ack.Chat == ack.Self {
		return false, delivery.ErrInvalid
	}
	// Never wait on another operation holding the ownership connection
	// from the SDK's synchronous callback. The caller can poll briefly.
	if !l.mu.TryLock() {
		return false, nil
	}
	defer l.mu.Unlock()
	if l.closed {
		return false, ErrRuntimeLeaseLost
	}
	q := db.New(l.conn)
	send, err := referencedSend(ctx, q, l.account, ack.Session, ack.Chat, ack.Stanza)
	if err != nil || send == nil {
		return false, err
	}
	if send.key.SenderID != ack.Self {
		return false, identity.ErrConflict
	}
	return q.NativeRetryEligible(ctx, db.NativeRetryEligibleParams{
		AccountID: l.account, WhatsappChat: ack.Chat, Stanza: ack.Stanza, Fingerprint: fp[:], SentAt: ack.Timestamp,
	})
}
