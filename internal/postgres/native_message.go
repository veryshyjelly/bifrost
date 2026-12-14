package postgres

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/postgres/db"
)

// Match whole candidate IDs against independently scoped evidence. Never
// extract the author, chat or direction by splitting a stored identifier.
func nativeAliases(d *identity.Directory, k db.NativeMessageKey) []string {
	ids := []string{k.StanzaID}
	for _, chat := range d.Aliases(k.WhatsappChat) {
		prefix := strconv.FormatBool(k.FromMe) + "_" + chat + "_" + k.StanzaID
		ids = append(ids, prefix)
		if strings.HasSuffix(chat, "@g.us") {
			for _, author := range d.Aliases(k.SenderID) {
				ids = append(ids, prefix+"_"+author)
			}
		}
	}
	return ids
}

// bindNativeKey runs under the queue and contact locks on the owning session.
// A replay can learn an alias, but must not create another job. The bool
// reports prior source/copy evidence, not proof of successful delivery.
func bindNativeKey(ctx context.Context, q *db.Queries, d *identity.Directory, k db.NativeMessageKey) (string, bool, error) {
	return resolveNativeKey(ctx, q, d, k, true)
}

// A participant supplied inside a peer quote is not independent evidence.
// Never let it bind an ID or alter the identity of a future source.
func resolveNativeKey(ctx context.Context, q *db.Queries, d *identity.Directory, k db.NativeMessageKey, bind bool) (string, bool, error) {
	if k.AccountID == "" || k.StanzaID == "" || k.WhatsappChat == "" || !identity.IsPerson(k.SenderID) || k.MessageID != "" {
		return "", false, delivery.ErrInvalid
	}
	k.SenderID = d.Canonical(k.SenderID)
	if !k.FromMe && !strings.HasSuffix(k.WhatsappChat, "@g.us") && k.SenderID != d.Canonical(k.WhatsappChat) {
		return "", false, identity.ErrConflict
	}
	aliases := nativeAliases(d, k)
	keys, err := q.NativeMessageKeys(ctx, db.NativeMessageKeysParams{AccountID: k.AccountID, WhatsappChat: k.WhatsappChat, Aliases: aliases})
	if err != nil {
		return "", false, err
	}
	if len(keys) > 1 {
		return "", false, identity.ErrConflict
	}
	if len(keys) == 1 {
		prior := keys[0]
		if prior.StanzaID != k.StanzaID || prior.FromMe != k.FromMe || d.Canonical(prior.SenderID) != k.SenderID {
			return "", false, identity.ErrConflict
		}
		k.MessageID = prior.MessageID
	}
	sources, err := q.RetainedNativeSources(ctx, db.RetainedNativeSourcesParams{AccountID: k.AccountID, WhatsappChat: k.WhatsappChat, Aliases: aliases})
	if err != nil {
		return "", false, err
	}
	for _, raw := range sources {
		var s identity.Source
		if json.Unmarshal(raw, &s) != nil || s.ChatID != k.WhatsappChat || s.Own != k.FromMe || s.MessageID == "" || (k.MessageID != "" && k.MessageID != s.MessageID) {
			return "", false, identity.ErrConflict
		}
		author := s.SenderID
		if s.Own {
			author = s.LinkSenderID
		}
		if d.Canonical(author) != k.SenderID {
			return "", false, identity.ErrConflict
		}
		k.MessageID = s.MessageID
	}
	copies, err := q.RetainedNativeCopies(ctx, db.RetainedNativeCopiesParams{AccountID: k.AccountID, WhatsappChat: k.WhatsappChat, Aliases: aliases})
	if err != nil {
		return "", false, err
	}
	for _, copy := range copies {
		if (copy.Direction == "out" && !k.FromMe) || (copy.Direction != "out" && len(sources) == 0 && len(keys) == 0) || (k.MessageID != "" && k.MessageID != copy.WhatsappMessageID) {
			return "", false, identity.ErrConflict
		}
		k.MessageID = copy.WhatsappMessageID
	}
	if k.MessageID == "" {
		k.MessageID = k.StanzaID
	}
	if bind && len(keys) == 0 {
		n, err := q.BindNativeMessage(ctx, db.BindNativeMessageParams(k))
		if err != nil {
			return "", false, err
		}
		if n != 1 {
			return "", false, identity.ErrConflict
		}
	}
	return k.MessageID, len(sources) > 0 || len(copies) > 0, nil
}
