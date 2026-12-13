package whatsmeow

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

// Stop the first writer after allocating its sequence number but before
// committing the Signal session, marker and encrypted inbox row.
type pausedInsert struct {
	*historyInbox
	inserted chan int
	release  chan struct{}
}

func (b *pausedInsert) PutBufferedEvent(ctx context.Context, hash [32]byte, body []byte, ts time.Time) error {
	if err := b.historyInbox.PutBufferedEvent(ctx, hash, body, ts); err != nil {
		return err
	}
	var pid int
	if err := b.db.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		return err
	}
	b.inserted <- pid
	select {
	case <-b.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func dispatchHistory(ctx context.Context, c *Client, n waBinary.Node) <-chan struct{} {
	done := make(chan struct{})
	go func() { defer close(done); c.handleEncryptedMessage(ctx, &n) }()
	return done
}

func awaitHistory(t *testing.T, ctx context.Context, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func waitForBlockedWriter(t *testing.T, ctx context.Context, db *pgx.Conn, pid int) {
	t.Helper()
	for {
		var waiting bool
		err := db.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_stat_activity
  WHERE datname=current_database() AND $1::integer=ANY(pg_blocking_pids(pid)))`, pid).Scan(&waiting)
		if err != nil {
			t.Fatal("writer did not block on first transaction", err)
		}
		if waiting {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestInboxDelayedWriter(t *testing.T) {
	dsn, device := historySchema(t)
	bridge, db := bridgeJournal(t)
	journal := openJournal(t, bridge)
	a, first := openHistoryInbox(t, dsn, "one")
	b, second := openHistoryInbox(t, dsn, "one")
	n1 := historyStanza(t, a, "first")
	n2 := historyStanza(t, b, "second")
	// A delayed message with an older provider timestamp must not jump the queue.
	n2.Attrs["t"] = "1600000000"
	paused := &pausedInsert{first, make(chan int, 1), make(chan struct{})}
	a.Store.EventBuffer = paused
	a.AddEventHandlerWithSuccessStatus(func(any) bool { return false })
	b.AddEventHandlerWithSuccessStatus(func(any) bool { return false })
	p1, p2 := attach(t, a), attach(t, b)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done1 := dispatchHistory(ctx, a, n1)
	var pid int
	select {
	case pid = <-paused.inserted:
	case <-done1:
		t.Fatal("first insert not reached")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	done2 := dispatchHistory(ctx, b, n2)
	waitForBlockedWriter(t, ctx, device, pid)
	assertPending(t, device, 0)
	close(paused.release)
	awaitHistory(t, ctx, done1)
	awaitHistory(t, ctx, done2)
	checkFirstReceipt(t, readFrame(t, p1), string(types.ReceiptTypePeerMsg), "first")
	checkFirstReceipt(t, readFrame(t, p2), string(types.ReceiptTypePeerMsg), "second")
	requireQuiet(t, a, observe(t, p1))
	requireQuiet(t, b, observe(t, p2))
	assertPending(t, device, 2)
	for range 2 {
		if err := second.handoff(ctx, journal, db, nil); err != nil {
			t.Fatal(err)
		}
	}
	var order string
	if err := db.QueryRow(ctx, `SELECT string_agg(dedup,',' ORDER BY id) FROM jobs`).Scan(&order); err != nil || order != "history:first,history:second" {
		t.Fatal("journal order", order, err)
	}
	assertPending(t, device, 0)
}

func TestInboxShutdownDuringCallback(t *testing.T) {
	dsn, device := historySchema(t)
	bridge, db := bridgeJournal(t)
	journal := openJournal(t, bridge)
	c, old := openHistoryInbox(t, dsn, "one")
	n := historyStanza(t, c, "first")
	late := historyStanza(t, c, "late")
	peer := attach(t, c)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	calls := 0
	c.AddEventHandlerWithSuccessStatus(func(any) bool {
		calls++
		if calls == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return false
			}
		}
		return true
	})
	done := dispatchHistory(ctx, c, n)
	awaitHistory(t, ctx, entered)
	checkFirstReceipt(t, readFrame(t, peer), string(types.ReceiptTypePeerMsg), "first")
	// Retire this handle without changing the persistent device identity or key.
	if _, err := device.Exec(ctx, `UPDATE history_writer SET epoch=2`); err != nil {
		t.Fatal(err)
	}
	requireQuiet(t, c, observe(t, peer))
	close(release)
	awaitHistory(t, ctx, done)
	assertPending(t, device, 1) // the successful stale callback could not clear its marker
	c.handleEncryptedMessage(ctx, &n)
	c.handleEncryptedMessage(ctx, &late)
	if calls != 1 {
		t.Fatal("callback dispatched on retired writer")
	}
	if err := old.handoff(ctx, journal, db, nil); !errors.Is(err, errRetired) {
		t.Fatal("retired writer admitted", err)
	}
	_, next := openInboxEpoch(t, dsn, "one", 2)
	if err := next.handoff(ctx, journal, db, nil); err != nil {
		t.Fatal(err)
	}
	assertPending(t, device, 0)
}

// Force ownership to change after the SDK sees a cache miss, before its
// separate decryption transaction has acquired the writer lock.
type retireOnMiss struct {
	store.EventBuffer
	device             *pgx.Conn
	retired, decrypted bool
}

func (b *retireOnMiss) DoDecryptionTxn(ctx context.Context, fn func(context.Context) error) error {
	if _, err := b.device.Exec(ctx, `UPDATE history_writer SET epoch=2`); err != nil {
		return err
	}
	b.retired = true
	return b.EventBuffer.DoDecryptionTxn(ctx, func(tx context.Context) error {
		b.decrypted = true
		return fn(tx)
	})
}

func TestInboxRetiredAfterLookup(t *testing.T) {
	dsn, device := historySchema(t)
	c, old := openHistoryInbox(t, dsn, "one")
	race := &retireOnMiss{EventBuffer: old, device: device}
	c.Store.EventBuffer = race
	c.AddEventHandlerWithSuccessStatus(func(any) bool { t.Error("retired writer dispatched"); return false })
	peer := attach(t, c)
	node := historyStanza(t, c, "first")
	c.handleEncryptedMessage(t.Context(), &node)
	requireQuiet(t, c, observe(t, peer))
	if !race.retired || race.decrypted {
		t.Fatal("expected retirement before decryption")
	}
	assertPending(t, device, 0)
	// The successor must still be able to decrypt the same ciphertext.
	next, _ := openInboxEpoch(t, dsn, "one", 2)
	next.AddEventHandlerWithSuccessStatus(func(any) bool { return false })
	peer = attach(t, next)
	next.handleEncryptedMessage(t.Context(), &node)
	checkFirstReceipt(t, readFrame(t, peer), string(types.ReceiptTypePeerMsg), "first")
	requireQuiet(t, next, observe(t, peer))
	assertPending(t, device, 1)
}

var errLostReply = errors.New("injected lost commit response")

type lostDecryptionReply struct {
	store.EventBuffer
	committed bool
}

func (b *lostDecryptionReply) DoDecryptionTxn(ctx context.Context, fn func(context.Context) error) error {
	if err := b.EventBuffer.DoDecryptionTxn(ctx, fn); err != nil {
		return err
	}
	b.committed = true
	return errLostReply
}

func TestInboxLostCommitReplies(t *testing.T) {
	ctx := t.Context()
	dsn, device := historySchema(t)
	bridge, db := bridgeJournal(t)
	journal := openJournal(t, bridge)
	c, b := openHistoryInbox(t, dsn, "one")
	lost := &lostDecryptionReply{EventBuffer: b}
	c.Store.EventBuffer = lost
	c.AddEventHandlerWithSuccessStatus(func(any) bool { t.Error("callback after unknown commit"); return false })
	peer := attach(t, c)
	n := historyStanza(t, c, "first")
	c.handleEncryptedMessage(ctx, &n)
	requireQuiet(t, c, observe(t, peer))
	if !lost.committed {
		t.Fatal("missed commit fault")
	}
	assertPending(t, device, 1)
	_, reopened := openHistoryInbox(t, dsn, "one")
	err := reopened.handoff(ctx, journal, db, func() error { return errLostReply })
	if !errors.Is(err, errLostReply) {
		t.Fatal("expected unknown journal outcome", err)
	}
	assertPending(t, device, 1)
	if err = reopened.handoff(ctx, journal, db, nil); err != nil {
		t.Fatal(err)
	}
	assertPending(t, device, 0)
	var count int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM jobs`).Scan(&count); err != nil || count != 1 {
		t.Fatal("duplicate or missing job", count, err)
	}
}
