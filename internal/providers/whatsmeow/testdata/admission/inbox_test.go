package whatsmeow

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"go.mau.fi/util/dbutil"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Probe only the transaction boundary. Don't copy plaintext or pretend a
// ciphertext hash can identify a source message for bridge admission.
type inboxProbe struct {
	store.EventBuffer
	db                *dbutil.Database
	crashBeforeCommit bool
}

func (b inboxProbe) PutBufferedEvent(ctx context.Context, hash [32]byte, body []byte, ts time.Time) error {
	if err := b.EventBuffer.PutBufferedEvent(ctx, hash, body, ts); err != nil {
		return err
	}
	_, err := b.db.Exec(ctx, `INSERT INTO probe_inbox (hash) VALUES ($1)`, hash[:])
	if err == nil && b.crashBeforeCommit {
		os.Exit(crashExit)
	}
	return err
}

func TestInboxCrashChild(t *testing.T) {
	fault := os.Getenv("BIFROST_PROBE_CRASH")
	if fault != "before_inbox_commit" && fault != "after_inbox_commit" {
		return
	}
	cfg, err := pgx.ParseConfig(os.Getenv("BIFROST_PROBE_DSN"))
	if err != nil {
		t.Fatal("device database configuration")
	}
	// Same dbutil instance and context as the SDK, not just the same DSN.
	db, err := dbutil.NewWithDB(stdlib.OpenDB(*cfg), "postgres")
	if err != nil {
		t.Fatal(err)
	}
	c := loadInbound(t, sqlstore.NewWithWrappedDB(db, nil), fixtureDeviceID())
	c.Store.EventBuffer = inboxProbe{c.Store.EventBuffer, db, fault == "before_inbox_commit"}
	bufferMessage(t, c, true)
	if fault == "after_inbox_commit" {
		os.Exit(crashExit)
	}
	t.Fatal("missed pre-commit crash")
}

func TestInboxTransaction(t *testing.T) {
	dsn, conn := probeSchema(t)
	inboundClient(t, dsn, true)
	if _, err := conn.Exec(t.Context(), `CREATE TABLE probe_inbox (hash bytea PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		fault string
		want  int
	}{
		{"before_inbox_commit", 0}, {"after_inbox_commit", 1},
	} {
		fault, want := tc.fault, tc.want
		crashProbe(t, "TestInboxCrashChild", dsn, fault)
		var buffered, staged, matched int
		err := conn.QueryRow(t.Context(), `SELECT count(b.ciphertext_hash), count(i.hash),
			count(*) FILTER (WHERE b.plaintext IS NOT NULL AND i.hash IS NOT NULL)
			FROM whatsmeow_event_buffer b FULL JOIN probe_inbox i ON i.hash=b.ciphertext_hash`).Scan(&buffered, &staged, &matched)
		if err != nil || buffered != want || staged != want || matched != want {
			t.Fatalf("%s: buffered=%d staged=%d matched=%d: %v", fault, buffered, staged, matched, err)
		}
	}
}

// Counterexample to reconstructing a receipt ID from the committed record.
// Supply two candidate outer IDs for exactly one buffered message. This is
// not a claim that WhatsApp actually changes IDs during redelivery.
func TestInboxEnvelopeAmbiguity(t *testing.T) {
	dsn, _ := probeSchema(t)
	src := bufferMessage(t, inboundClient(t, dsn, true), true)
	// Also exercise the peer category with an outer text type (upstream #1364).
	src.node.Attrs["type"] = "text"
	for _, id := range []string{"source-one", "source-two"} {
		c := inboundClient(t, dsn, false)
		p := attach(t, c)
		src.node.Attrs["id"] = id
		var callbackID string
		c.AddEventHandlerWithSuccessStatus(func(raw any) bool {
			if m, ok := raw.(*events.Message); ok && m.RawMessage.GetProtocolMessage().GetHistorySyncNotification() != nil {
				callbackID = m.Info.ID
			}
			return false // leave the same SDK record pending
		})
		c.handleEncryptedMessage(t.Context(), &src.node)
		if callbackID != id {
			t.Fatal("history callback did not use the outer ID")
		}
		checkFirstReceipt(t, readFrame(t, p), string(types.ReceiptTypePeerMsg), id)
		requireQuiet(t, c, observe(t, p))
	}
}
