package whatsmeow

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"go.mau.fi/libsignal/ecc"
	"go.mau.fi/libsignal/keys/prekey"
	"go.mau.fi/libsignal/util/optional"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func historySchema(t *testing.T) (string, *pgx.Conn) {
	t.Helper()
	t.Setenv("BIFROST_PROBE_STAGE_KEY", rand.Text())
	dsn, conn := probeSchema(t)
	inboundClient(t, dsn, true)
	if _, err := conn.Exec(t.Context(), stageDDL); err != nil {
		t.Fatal(err)
	}
	return dsn, conn
}

// Encrypt with a separate, synthetic Signal sender. Only this process knows
// the original stanza. Neither recovery nor the journal can ask for it again.
func historyStanza(t *testing.T, c *Client, id string) waBinary.Node {
	t.Helper()
	return notificationStanza(t, c, id, &waE2E.HistorySyncNotification{
		DirectPath: proto.String("/synthetic/history"), MediaKey: []byte("fixture-only"), ChunkOrder: proto.Uint32(7),
	})
}

func notificationStanza(t *testing.T, c *Client, id string, notification *waE2E.HistorySyncNotification) waBinary.Node {
	t.Helper()
	msg := &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type:                    waE2E.ProtocolMessage_HISTORY_SYNC_NOTIFICATION.Enum(),
		HistorySyncNotification: notification,
	}}
	from := c.Store.GetLID()
	enc := encryptFixture(t, c, from, msg)
	return waBinary.Node{Tag: "message", Content: []waBinary.Node{enc},
		Attrs: waBinary.Attrs{"from": from, "id": id, "t": "1700000000", "category": "peer", "type": "text"}}
}

func encryptFixture(t *testing.T, c *Client, from types.JID, msg *waE2E.Message) waBinary.Node {
	t.Helper()
	recipient := c.Store
	s := recipient.Container.(*sqlstore.Container)
	sender, err := s.GetDevice(t.Context(), from)
	if err != nil {
		t.Fatal("load synthetic sender")
	}
	if sender == nil {
		sender = s.NewDevice()
		sender.ID = &from
		sender.Account = recipient.Account
		if err := sender.Save(t.Context()); err != nil {
			t.Fatal("save synthetic sender")
		}
	}
	key := recipient.SignedPreKey
	bundle := prekey.NewBundle(recipient.RegistrationID, uint32(recipient.ID.Device), optional.NewEmptyUint32(),
		key.KeyID, nil, ecc.NewDjbECPublicKey(*key.Pub), *key.Signature, recipient.GetIdentityKeyPair().PublicKey())
	body, err := proto.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	enc, _, err := NewClient(sender, nil).encryptMessageForDevice(t.Context(), body, *recipient.ID, bundle, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return *enc
}

type exitBuffer struct {
	store.EventBuffer
	before bool
}

func (b exitBuffer) DoDecryptionTxn(ctx context.Context, fn func(context.Context) error) error {
	err := b.EventBuffer.DoDecryptionTxn(ctx, func(tx context.Context) error {
		if err := fn(tx); err != nil {
			return err
		}
		if b.before {
			os.Exit(crashExit)
		}
		return nil
	})
	if err == nil {
		os.Exit(crashExit)
	}
	return err
}

func TestInboxHistoryChild(t *testing.T) {
	fault := os.Getenv("BIFROST_PROBE_CRASH")
	switch fault {
	case "before_stage", "after_stage", "after_peer", "after_journal":
	default:
		return
	}
	ctx := t.Context()
	c, b := openHistoryInbox(t, os.Getenv("BIFROST_PROBE_DSN"), "one")
	if fault == "after_journal" {
		dsn := os.Getenv("BIFROST_PROBE_JOURNAL")
		bridge, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal("open bridge")
		}
		defer bridge.Close(ctx)
		err = b.handoff(ctx, openJournal(t, dsn), bridge, func() error { os.Exit(crashExit); return nil })
		t.Fatalf("missed journal commit: %v", err)
	}
	n := historyStanza(t, c, "source-one")
	peer := attach(t, c)
	if fault != "after_peer" {
		c.Store.EventBuffer = exitBuffer{b, fault == "before_stage"}
	}
	c.AddEventHandlerWithSuccessStatus(func(any) bool {
		checkFirstReceipt(t, readFrame(t, peer), string(types.ReceiptTypePeerMsg), "source-one")
		if fault != "after_peer" {
			t.Fatal("unexpected callback")
		}
		os.Exit(crashExit)
		return false
	})
	c.handleEncryptedMessage(ctx, &n)
	t.Fatal("missed crash boundary")
}

func assertPending(t *testing.T, device *pgx.Conn, want int) {
	t.Helper()
	var pending, markers, matched int
	err := device.QueryRow(t.Context(), `SELECT count(i.sealed),count(b.plaintext),
 count(*) FILTER (WHERE i.sealed IS NOT NULL AND b.plaintext=i.binding AND position('/synthetic/history'::bytea IN i.sealed)=0)
 FROM history_inbox i FULL JOIN whatsmeow_event_buffer b ON b.ciphertext_hash=i.hash`).Scan(&pending, &markers, &matched)
	if err != nil || pending != want || markers != want || matched != want {
		t.Fatalf("pending=%d markers=%d matched=%d want=%d: %v", pending, markers, matched, want, err)
	}
}

func TestInboxHistoryRecovery(t *testing.T) {
	for _, fault := range []string{"after_stage", "after_peer"} {
		t.Run(fault, func(t *testing.T) {
			ctx := t.Context()
			device, conn := historySchema(t)
			bridge, db := bridgeJournal(t)
			t.Setenv("BIFROST_PROBE_JOURNAL", bridge)
			crashProbe(t, "TestInboxHistoryChild", device, "before_stage")
			assertPending(t, conn, 0)
			crashProbe(t, "TestInboxHistoryChild", device, fault)
			assertPending(t, conn, 1)
			journal := openJournal(t, bridge)
			_, stale := openHistoryInbox(t, device, "two")
			if err := stale.handoff(ctx, journal, db, nil); !errors.Is(err, errEvidence) {
				t.Fatal("stale scope admitted", err)
			}
			_, b := openHistoryInbox(t, device, "one")
			if _, err := db.Exec(ctx, `ALTER TABLE jobs ADD CONSTRAINT fail_probe CHECK (false)`); err != nil {
				t.Fatal(err)
			}
			if err := b.handoff(ctx, journal, db, nil); err == nil {
				t.Fatal("admitted despite rollback")
			}
			assertPending(t, conn, 1)
			if _, err := db.Exec(ctx, `ALTER TABLE jobs DROP CONSTRAINT fail_probe`); err != nil {
				t.Fatal(err)
			}
			crashProbe(t, "TestInboxHistoryChild", device, "after_journal")
			assertPending(t, conn, 1)
			if err := b.handoff(ctx, journal, db, nil); err != nil {
				t.Fatal(err)
			}
			assertPending(t, conn, 0)
			var packet historyPacket
			var count int
			if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM jobs),payload FROM jobs WHERE kind='probe-history' AND state='pending' AND dedup='history:source-one'`).Scan(&count, &packet); err != nil || count != 1 {
				t.Fatal("expected one recovered job", err)
			}
			r, err := b.open(packet)
			if err != nil {
				t.Fatal(err)
			}
			h, err := r.notification()
			if err != nil || h.GetDirectPath() != "/synthetic/history" || string(h.GetMediaKey()) != "fixture-only" || h.GetChunkOrder() != 7 ||
				r.Envelope.Info.ID != "source-one" || r.Envelope.Info.Sender.User != "567" || r.Envelope.Info.Timestamp.Unix() != 1700000000 {
				t.Fatal("incomplete recovered history notification")
			}
		})
	}
}

func TestInboxHistoryRefusal(t *testing.T) {
	for _, fault := range []string{"insert", "commit", "missing", "tamper", "other-id", "duplicate"} {
		t.Run(fault, func(t *testing.T) {
			ctx := t.Context()
			dsn, conn := historySchema(t)
			c, _ := openHistoryInbox(t, dsn, "one")
			node := historyStanza(t, c, "source-one")
			exec := func(sql string) {
				t.Helper()
				if _, err := conn.Exec(ctx, sql); err != nil {
					t.Fatal(err)
				}
			}
			switch fault {
			case "insert":
				exec(`ALTER TABLE history_inbox ADD CONSTRAINT fail_stage CHECK(false)`)
			case "commit":
				exec(`CREATE TABLE empty_parent (hash bytea PRIMARY KEY); ALTER TABLE history_inbox ADD FOREIGN KEY (hash) REFERENCES empty_parent(hash) DEFERRABLE INITIALLY DEFERRED`)
			default:
				p := attach(t, c)
				c.AddEventHandlerWithSuccessStatus(func(any) bool { return false })
				c.handleEncryptedMessage(ctx, &node)
				checkFirstReceipt(t, readFrame(t, p), string(types.ReceiptTypePeerMsg), "source-one")
				requireQuiet(t, c, observe(t, p))
				assertPending(t, conn, 1)
				switch fault {
				case "missing":
					exec(`DELETE FROM history_inbox`)
				case "tamper":
					exec(`UPDATE history_inbox SET sealed=set_byte(sealed,0,get_byte(sealed,0)#1)`)
				case "other-id":
					node.Attrs["id"] = "source-two"
				}
				c, _ = openHistoryInbox(t, dsn, "one")
			}
			calls := 0
			c.AddEventHandlerWithSuccessStatus(func(any) bool { calls++; return false })
			p := attach(t, c)
			c.handleEncryptedMessage(ctx, &node)
			if fault == "duplicate" {
				if calls != 1 {
					t.Fatal("expected validated replay")
				}
				checkFirstReceipt(t, readFrame(t, p), string(types.ReceiptTypePeerMsg), "source-one")
				assertPending(t, conn, 1)
			} else if calls != 0 {
				t.Fatal("dispatch without valid staging")
			}
			requireQuiet(t, c, observe(t, p))
			if fault == "insert" || fault == "commit" {
				assertPending(t, conn, 0)
			}
		})
	}
}

func TestInboxOrderedHandoff(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		name := "ordered"
		if conflict {
			name = "conflicting-job"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			dsn, device := historySchema(t)
			bridge, db := bridgeJournal(t)
			journal := openJournal(t, bridge)
			c, b := openHistoryInbox(t, dsn, "one")
			p := attach(t, c)
			c.AddEventHandlerWithSuccessStatus(func(any) bool { return false })
			for _, id := range []string{"first", "second"} {
				node := historyStanza(t, c, id)
				c.handleEncryptedMessage(ctx, &node)
				readFrame(t, p)
			}
			requireQuiet(t, c, observe(t, p))
			assertPending(t, device, 2)
			if conflict {
				added, err := journal.Admit(ctx, &delivery.Event{AccountID: "fixture-account", Kind: "probe-history", Stream: "fixture-history", Dedup: "history:first", Payload: []byte(`{"other":true}`)}, nil)
				if err != nil || !added {
					t.Fatal("conflict fixture", err)
				}
				if err = b.handoff(ctx, journal, db, nil); !errors.Is(err, errEvidence) {
					t.Fatal("conflicting job accepted", err)
				}
				assertPending(t, device, 2)
				return
			}
			for i := range 2 {
				if err := b.handoff(ctx, journal, db, nil); err != nil {
					t.Fatal(err)
				}
				assertPending(t, device, 1-i)
			}
			var order string
			if err := db.QueryRow(ctx, `SELECT string_agg(dedup,',' ORDER BY id) FROM jobs`).Scan(&order); err != nil || order != "history:first,history:second" {
				t.Fatal("history order", order, err)
			}
		})
	}
}
