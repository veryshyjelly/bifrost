package whatsmeow

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// Only sender-authored text edits in a remote LID DM. In BuildEdit the
// original key is from the sender's perspective: its remote is our account.
func isIncomingEdit(e EventBufferEnvelope) bool {
	i := e.Info
	return !i.IsFromMe && !i.IsGroup && i.Category == "" && i.Edit == types.EditAttributeMessageEdit &&
		i.Sender.Server == types.HiddenUserServer && i.Chat == i.Sender.ToNonAD() && (e.Type == "pkmsg" || e.Type == "msg")
}

func (r historyRecord) validate() error {
	if !isIncomingEdit(r.Envelope) {
		_, err := r.notification()
		return err
	}
	msg, err := r.message()
	if err != nil {
		return err
	}
	edit := msg.GetEditedMessage().GetMessage().GetProtocolMessage()
	key := edit.GetKey()
	if msg.GetProtocolMessage() != nil || edit.GetType() != waE2E.ProtocolMessage_MESSAGE_EDIT ||
		key.GetRemoteJID() != fixtureDeviceID().ToNonAD().String() || !key.GetFromMe() || key.GetParticipant() != "" ||
		key.GetID() == "" || key.GetID() == r.Envelope.Info.ID || edit.GetTimestampMS() <= 0 || edit.GetEditedMessage().GetConversation() == "" {
		return errEvidence
	}
	return nil
}

// The mutation is the outer DM stanza, not its target, timestamp, encrypted
// transport, or the device generation. Conflicting targets are not new work.
func editKey(e EventBufferEnvelope) string {
	scope := [...]string{"fixture-account", "incoming-edit", e.Info.Chat.String(), e.Info.Sender.ToNonAD().String(), e.Info.ID}
	raw, _ := json.Marshal(scope)
	return fmt.Sprintf("edit:%x", sha256.Sum256(raw))
}

// A fresh Signal encryption of the same edit need not have the original
// padding, ciphertext, or AES-GCM nonce. Verify both authenticated records
// and the complete unpadded message before retiring the replay.
func (b *historyInbox) verifyEdit(ctx context.Context, bridge *pgx.Conn, event delivery.Event, r historyRecord) error {
	var packet historyPacket
	err := bridge.QueryRow(ctx, `SELECT payload FROM jobs
 WHERE account_id=$1 AND dedup=$2 AND kind=$3 AND stream=$4`,
		event.AccountID, event.Dedup, event.Kind, event.Stream).Scan(&packet)
	if err != nil {
		return err
	}
	original, err := b.open(packet)
	if err != nil || !isIncomingEdit(original.Envelope) || editKey(original.Envelope) != event.Dedup {
		return errEvidence
	}
	a, err := original.message()
	if err != nil {
		return err
	}
	replay, err := r.message()
	if err != nil || !proto.Equal(a, replay) {
		return errEvidence
	}
	return nil
}

func editFixture(t *testing.T, c *Client, id, text string) waBinary.Node {
	t.Helper()
	return editFrom(t, c, "456", id, "original", text)
}

func editFrom(t *testing.T, c *Client, user, id, target, text string) waBinary.Node {
	t.Helper()
	sender := types.NewJID(user, types.HiddenUserServer)
	msg := c.BuildEdit(c.Store.GetJID().ToNonAD(), target, &waE2E.Message{Conversation: proto.String(text)})
	// Both the server second and the original edit millisecond collide.
	msg.GetEditedMessage().GetMessage().GetProtocolMessage().TimestampMS = proto.Int64(1700000000000)
	enc := encryptFixture(t, c, sender, msg)
	return waBinary.Node{Tag: "message", Content: []waBinary.Node{enc}, Attrs: waBinary.Attrs{
		"id": id, "type": "text", "t": "1700000000", "from": sender, "edit": string(getEditAttribute(msg)),
	}}
}

func acceptEdit(t *testing.T, dsn string, node waBinary.Node, wantCallback bool) {
	t.Helper()
	c, _ := openHistoryInbox(t, dsn, "one")
	peer := attach(t, c)
	calls := 0
	c.AddEventHandlerWithSuccessStatus(func(raw any) bool {
		m, ok := raw.(*events.Message)
		if !ok || !m.IsEdit || m.Info.ID != node.Attrs["id"] || m.Message.GetProtocolMessage().GetKey().GetID() != "original" {
			return false
		}
		calls++
		return true // SDK may clear its marker; the inbox must remain recoverable.
	})
	c.handleEncryptedMessage(t.Context(), &node)
	if (calls == 1) != wantCallback || calls > 1 {
		t.Fatal("unexpected edit callbacks", calls)
	}
	checkFirstReceipt(t, readFrame(t, peer), string(types.ReceiptTypeInactive), node.Attrs["id"].(string))
	requireQuiet(t, c, observe(t, peer))
}

func TestInboxEditsChild(t *testing.T) {
	if os.Getenv("BIFROST_PROBE_CRASH") != "after_edits" {
		return
	}
	dsn := os.Getenv("BIFROST_PROBE_DSN")
	c, _ := openHistoryInbox(t, dsn, "one")
	first := editFixture(t, c, "edit-z", "first")
	acceptEdit(t, dsn, first, true)
	acceptEdit(t, dsn, editFixture(t, c, "edit-a", "second"), true)
	acceptEdit(t, dsn, first, false)
	acceptEdit(t, dsn, editFixture(t, c, "edit-z", "first"), true)
	os.Exit(crashExit)
}

func assertEditsStaged(t *testing.T, device *pgx.Conn, want int) {
	t.Helper()
	var staged, markers int
	err := device.QueryRow(t.Context(), `SELECT count(i.sealed),count(b.plaintext)
 FROM history_inbox i FULL JOIN whatsmeow_event_buffer b ON b.ciphertext_hash=i.hash`).Scan(&staged, &markers)
	if err != nil || staged != want || markers != 0 {
		t.Fatalf("staged=%d markers=%d want=%d: %v", staged, markers, want, err)
	}
}

func TestInboxDistinctEdits(t *testing.T) {
	ctx := t.Context()
	device, conn := historySchema(t)
	bridge, db := bridgeJournal(t)
	t.Setenv("BIFROST_PROBE_JOURNAL", bridge)
	crashProbe(t, "TestInboxEditsChild", device, "after_edits")
	assertEditsStaged(t, conn, 3)
	// Lose the first handoff response as well, with the second edit waiting.
	crashProbe(t, "TestInboxHistoryChild", device, "after_journal")
	assertEditsStaged(t, conn, 3)
	if _, err := conn.Exec(ctx, `UPDATE history_writer SET epoch=2`); err != nil {
		t.Fatal(err)
	}
	_, b := openInboxEpoch(t, device, "one", 2)
	journal := openJournal(t, bridge)
	for i := range 3 {
		if err := b.handoff(ctx, journal, db, nil); err != nil {
			t.Fatal(err)
		}
		assertEditsStaged(t, conn, 2-i)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM jobs`).Scan(&count); err != nil || count != 2 {
		t.Fatal("expected two edits", count, err)
	}
	for _, want := range []struct{ id, text string }{{"edit-z", "first"}, {"edit-a", "second"}} {
		job, err := journal.Claim(ctx, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		var packet historyPacket
		if err = json.Unmarshal(job.Payload, &packet); err != nil {
			t.Fatal(err)
		}
		record, err := b.open(packet)
		if err != nil {
			t.Fatal(err)
		}
		msg, err := record.message()
		if err != nil {
			t.Fatal(err)
		}
		edit := msg.GetEditedMessage().GetMessage().GetProtocolMessage()
		if job.Kind != "probe-edit" || job.Dedup != editKey(record.Envelope) || record.Envelope.Info.ID != want.id ||
			edit.GetKey().GetID() != "original" || edit.GetEditedMessage().GetConversation() != want.text {
			t.Fatal("edit identity, content or order changed")
		}
		if _, err = journal.Claim(ctx, time.Minute); !errors.Is(err, delivery.ErrNoJob) {
			t.Fatal("edit overtook active claim", err)
		}
		if err = journal.SetJobState(ctx, job, delivery.Done, 0); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInboxEditConflict(t *testing.T) {
	ctx := t.Context()
	device, conn := historySchema(t)
	bridge, db := bridgeJournal(t)
	journal := openJournal(t, bridge)
	c, b := openHistoryInbox(t, device, "one")
	acceptEdit(t, device, editFixture(t, c, "same-id", "original edit"), true)
	if err := b.handoff(ctx, journal, db, nil); err != nil {
		t.Fatal(err)
	}
	acceptEdit(t, device, editFixture(t, c, "same-id", "conflicting edit"), true)
	if err := b.handoff(ctx, journal, db, nil); !errors.Is(err, errEvidence) {
		t.Fatal("conflicting replay retired", err)
	}
	assertEditsStaged(t, conn, 1)
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM jobs`).Scan(&count); err != nil || count != 1 {
		t.Fatal("duplicate job", count, err)
	}
}

func TestInboxEditScope(t *testing.T) {
	ctx := t.Context()
	device, conn := historySchema(t)
	bridge, db := bridgeJournal(t)
	journal := openJournal(t, bridge)
	c, b := openHistoryInbox(t, device, "one")
	for _, user := range []string{"456", "789"} {
		acceptEdit(t, device, editFrom(t, c, user, "same-id", "original", "same text"), true)
		if err := b.handoff(ctx, journal, db, nil); err != nil {
			t.Fatal(err)
		}
	}
	assertEditsStaged(t, conn, 0)
	var separate bool
	if err := db.QueryRow(ctx, `SELECT count(DISTINCT dedup)=2 AND count(DISTINCT stream)=2 FROM jobs`).Scan(&separate); err != nil || !separate {
		t.Fatal("merged unrelated edits", err)
	}
}

func TestInboxEditRefusal(t *testing.T) {
	for _, fault := range []string{"missing-target", "no-mutation-id", "missing-edit-attribute", "rollback"} {
		t.Run(fault, func(t *testing.T) {
			ctx := t.Context()
			device, conn := historySchema(t)
			c, _ := openHistoryInbox(t, device, "one")
			target := "original"
			switch fault {
			case "missing-target":
				target = ""
			case "no-mutation-id":
				target = "edit-id"
			case "rollback":
				if _, err := conn.Exec(ctx, `ALTER TABLE history_inbox ADD CONSTRAINT refuse_edit CHECK (false)`); err != nil {
					t.Fatal(err)
				}
			}
			node := editFrom(t, c, "456", "edit-id", target, "edited")
			if fault == "missing-edit-attribute" {
				delete(node.Attrs, "edit")
			}
			peer := attach(t, c)
			c.AddEventHandlerWithSuccessStatus(func(any) bool { t.Error("refused edit dispatched"); return false })
			c.handleEncryptedMessage(ctx, &node)
			requireQuiet(t, c, observe(t, peer))
			assertPending(t, conn, 0)
			if fault == "rollback" {
				if _, err := conn.Exec(ctx, `ALTER TABLE history_inbox DROP CONSTRAINT refuse_edit`); err != nil {
					t.Fatal(err)
				}
				// The same Signal ciphertext must still be decryptable on restart.
				acceptEdit(t, device, node, true)
				assertEditsStaged(t, conn, 1)
			}
		})
	}
}

// The SDK recovers a handler panic and may still acknowledge. Admission
// must not depend on the callback finishing or on the SDK marker surviving.
func TestInboxEditCallbackPanic(t *testing.T) {
	device, conn := historySchema(t)
	c, _ := openHistoryInbox(t, device, "one")
	node := editFixture(t, c, "panic-id", "edit")
	peer := attach(t, c)
	entered := false
	c.AddEventHandlerWithSuccessStatus(func(any) bool {
		entered = true
		panic("fixture callback")
	})
	c.handleEncryptedMessage(t.Context(), &node)
	if !entered {
		t.Fatal("missed callback fault")
	}
	checkFirstReceipt(t, readFrame(t, peer), string(types.ReceiptTypeInactive), "panic-id")
	requireQuiet(t, c, observe(t, peer))
	assertEditsStaged(t, conn, 1)
	bridge, db := bridgeJournal(t)
	_, reopened := openHistoryInbox(t, device, "one")
	if err := reopened.handoff(t.Context(), openJournal(t, bridge), db, nil); err != nil {
		t.Fatal(err)
	}
	assertEditsStaged(t, conn, 0)
}
