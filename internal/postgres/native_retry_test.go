package postgres

import (
	"strconv"
	"testing"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/postgres/db"
)

func TestNativePrivateRetryEvidence(t *testing.T) {
	ctx := t.Context()
	f := newOutgoingFixture(t, false)
	fp := [32]byte{1}
	group := f.send(t)
	f.wire.chat = "12025550123@s.whatsapp.net"
	var seq int
	send := func() identity.NativeSendReceipt {
		seq++
		if r := f.outgoing(t, "tg:200:"+strconv.Itoa(seq), "200", ownerText(seq, 123, "Private")); r.State != delivery.Done {
			t.Fatal(r)
		}
		ack := identity.NativeSendReceipt{Session: outboundSession, Self: outboundSelf, Chat: mentionAlice, Stanza: f.wire.ids[seq]}
		if err := f.store.pool.QueryRow(ctx, `SELECT (receipt->>'timestamp')::bigint FROM message_mappings WHERE whatsapp_message_id=$1`, ack.Stanza).Scan(&ack.Timestamp); err != nil {
			t.Fatal(err)
		}
		if ok, err := f.lease.CanRetryNative(ctx, fp, ack); !ok || err != nil {
			t.Fatal("missing proof for completed private send", err)
		}
		return ack
	}
	deny := func(pin [32]byte, ack identity.NativeSendReceipt) {
		t.Helper()
		if ok, _ := f.lease.CanRetryNative(ctx, pin, ack); ok {
			t.Fatal("accepted unverified retry")
		}
	}
	ack := send()
	deny([32]byte{2}, ack)
	for _, mutate := range []func(*identity.NativeSendReceipt){
		func(a *identity.NativeSendReceipt) { a.Self = mentionBob },
		func(a *identity.NativeSendReceipt) { a.Chat = mentionBob },
		func(a *identity.NativeSendReceipt) { a.Chat = mentionGroup; a.Stanza = group },
		func(a *identity.NativeSendReceipt) { a.Session = "other" },
		func(a *identity.NativeSendReceipt) { a.Timestamp++ },
		func(a *identity.NativeSendReceipt) { a.Stanza = identity.NativeSendID(a.Session, "other") },
	} {
		wrong := ack
		mutate(&wrong)
		deny(fp, wrong)
	}
	if err := f.store.queries.SetMessageRevoked(ctx, db.SetMessageRevokedParams{AccountID: outboundAccount, WhatsappChat: ack.Chat, MessageID: ack.Stanza}); err != nil {
		t.Fatal(err)
	}
	deny(fp, ack)
	ack = send()
	if _, err := f.store.pool.Exec(ctx, `INSERT INTO message_latest_edits(account_id,whatsapp_chat,message_id,body,job_id) SELECT account_id,whatsapp_chat,$1,'changed',job_id FROM relay_plans WHERE whatsapp_chat=$2 LIMIT 1`, ack.Stanza, ack.Chat); err != nil {
		t.Fatal(err)
	}
	deny(fp, ack)
	ack = send()
	if err := f.store.queries.SaveOutboundEdit(ctx, db.SaveOutboundEditParams{AccountID: outboundAccount, WhatsappChat: ack.Chat, MessageID: ack.Stanza, BodyHash: "changed"}); err != nil {
		t.Fatal(err)
	}
	deny(fp, ack)
	ack = send()
	if _, err := f.store.pool.Exec(ctx, `UPDATE message_mappings SET deleted=true WHERE whatsapp_message_id=$1`, ack.Stanza); err != nil {
		t.Fatal(err)
	}
	deny(fp, ack)
	ack = send()
	if _, err := f.store.pool.Exec(ctx, `UPDATE effects SET state='uncertain' WHERE result->>'messageId'=$1`, ack.Stanza); err != nil {
		t.Fatal(err)
	}
	deny(fp, ack)
	ack = send()
	var mappings, effects int
	if err := f.store.pool.QueryRow(ctx, `SELECT count(*),count(DISTINCT e.effect_key) FROM message_mappings m JOIN effects e ON e.effect_key=m.plan_key AND e.result=m.receipt WHERE m.direction='out' AND m.whatsapp_chat=$1`, mentionAlice).Scan(&mappings, &effects); err != nil || mappings != seq || effects != seq || len(f.wire.packets) != seq+1 {
		t.Fatal("changed delivery evidence", mappings, effects, err)
	}
	if err := f.lease.Close(ctx); err != nil {
		t.Fatal(err)
	}
	deny(fp, ack)
}
