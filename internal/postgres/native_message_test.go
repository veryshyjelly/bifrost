package postgres

import (
	"errors"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/postgres/db"
	"testing"
)

func TestNativeKeyRetainsScopedSources(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	const chat = "123456@g.us"
	const sender = "12025550123@c.us"
	const id = "A_B"
	const serialized = "false_" + chat + "_" + id + "_" + sender
	e := sourceEvent(t, "legacy", chat, map[string]any{"id": serialized, "author": sender})
	admitSource(t, s, e)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rollback(tx)
	q := s.queries.WithTx(tx)
	d, err := directory(ctx, q, e.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	k := db.NativeMessageKey{AccountID: e.AccountID, WhatsappChat: chat, StanzaID: id, SenderID: sender}
	for range 2 {
		if got, seen, err := bindNativeKey(ctx, q, d, k); err != nil || !seen || got != serialized {
			t.Fatal(got, seen, err)
		}
	}
	other := k
	other.WhatsappChat = "234567@g.us"
	if got, seen, err := bindNativeKey(ctx, q, d, other); err != nil || seen || got != id {
		t.Fatal(got, seen, err)
	}
	for _, change := range []func(*db.NativeMessageKey){func(n *db.NativeMessageKey) { n.SenderID = "12025550124@c.us" }, func(n *db.NativeMessageKey) { n.FromMe = true }, func(n *db.NativeMessageKey) { n.StanzaID = serialized }} {
		bad := k
		change(&bad)
		if _, _, err := bindNativeKey(ctx, q, d, bad); !errors.Is(err, identity.ErrConflict) {
			t.Fatal("accepted conflicting key", err)
		}
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	j := claim(t, s)
	frozen, err := s.NormalizeIncoming(ctx, j)
	if err != nil || frozen.MessageID != serialized || j.Dedup != e.Dedup {
		t.Fatal("legacy job changed", err)
	}
}
