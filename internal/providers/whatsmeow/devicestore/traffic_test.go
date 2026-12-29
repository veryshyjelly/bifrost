package devicestore

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	native "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// Run only through TestIsolatedDeviceStore. No provider connection, imported
// state or external database. Reopen both leases between traffic batches.
func testInboxTraffic(t *testing.T, bridge *postgres.Store, account, dsn string, fp [32]byte) {
	duration := time.Duration(0)
	if raw := os.Getenv("BIFROST_TEST_INBOX_SOAK"); raw != "" {
		var err error
		duration, err = time.ParseDuration(raw)
		if err != nil || duration <= 0 {
			t.Fatal("invalid inbox soak duration")
		}
	}
	initial, err := bridge.Counts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	next := start.Add(5 * time.Minute)
	for cycle := 1; ; cycle++ {
		err := WithInbox(t.Context(), bridge, account, dsn, fp, [32]byte{1}, func(ctx context.Context, s *Session, b *Inbox, l *postgres.RuntimeLease) error {
			if err := b.prepareProtocol(ctx, s.Device); err != nil {
				return err
			}
			receiver := native.Receiver{Self: b.self, LID: b.lid, Store: l, Fingerprint: fp, Session: "fixture-session"}
			source := types.MessageSource{Sender: types.NewJID("12025550124", types.DefaultUserServer), Chat: types.NewJID("12345678", types.GroupServer), IsGroup: true}
			first := time.Now().UTC().Truncate(time.Second)
			stageAt := func(src types.MessageSource, id string, m *waE2E.Message, edit types.EditAttribute, ts time.Time) {
				t.Helper()
				info := types.MessageInfo{MessageSource: src, ID: id, Edit: edit, Timestamp: ts}
				raw, err := proto.Marshal(m)
				if err != nil {
					t.Fatal(err)
				}
				hash := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", id, ts.Unix())))
				entry := record{Envelope: wm.EventBufferEnvelope{Type: "msg", Version: 2, Info: info}, Padded: append(raw, 1)}
				if err = b.DoDecryptionTxn(ctx, func(tx context.Context) error { return b.stage(tx, hash, entry) }); err != nil {
					t.Fatal(err)
				}
				if err = b.ClearBufferedEventPlaintext(ctx, hash); err != nil {
					t.Fatal(err)
				}
			}
			stage := func(id string, m *waE2E.Message, edit types.EditAttribute) {
				stageAt(source, id, m, edit, first)
			}
			prefix := fmt.Sprintf("stress-%d-", cycle)
			text := &waE2E.Message{Conversation: proto.String("fixture")}
			stage(prefix+"retry", text, "")
			// Interrupt after the durable commit but before clearing the inbox.
			if done, err := b.Handoff(ctx, func(c context.Context, e *events.Message) error {
				if err := receiver.Admit(c, e); err != nil {
					return err
				}
				return delivery.ErrUnsupported
			}); done || err != delivery.ErrUnsupported {
				t.Fatal("failed execution acknowledged", err)
			}
			// The same stanza can return in a new envelope during startup
			// and again after dispatch starts. Neither creates another job.
			stageAt(source, prefix+"retry", text, "", first.Add(-time.Second))
			status := source
			status.Chat = types.StatusBroadcastJID
			stageAt(status, prefix+"post", text, "", first)
			stageAt(status, prefix+"post", text, "", first.Add(time.Hour))
			stage(prefix+"action", &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Text: proto.String("x")}}, types.EditAttributeMessageEdit)
			stage(prefix+"startup", text, "")
			active, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			received := make(chan string, 16)
			err := b.serve(active, s.Check, func(c context.Context, e *events.Message) error {
				err := receiver.Admit(c, e)
				if err == nil {
					select {
					case received <- e.Info.ID:
					case <-c.Done():
						return c.Err()
					}
				}
				return err
			}, func(work context.Context) error {
				stageAt(source, prefix+"retry", text, "", first.Add(time.Second))
				stageAt(status, prefix+"post", text, "", first.Add(-time.Hour))
				for i := range 4 {
					stage(fmt.Sprintf("%stemplate-%d", prefix, i), &waE2E.Message{TemplateMessage: &waE2E.TemplateMessage{}}, "")
					stage(fmt.Sprintf("%slive-%d", prefix, i), text, "")
				}
				for _, id := range []string{"retry", "retry", "post", "post", "startup", "retry", "post", "live-0", "live-1", "live-2", "live-3"} {
					select {
					case got := <-received:
						if got != prefix+id {
							t.Fatalf("out of order: %s want %s", got, prefix+id)
						}
					case <-work.Done():
						return context.Cause(work)
					}
				}
				// The callback precedes marker commit. Wait for the last commit before shutdown.
				for {
					var sealed int
					if err := b.db.QueryRow(work, "SELECT count(*) FROM bifrost_inbox WHERE sealed IS NOT NULL").Scan(&sealed); err != nil {
						return err
					}
					if sealed == 0 {
						return nil
					}
					time.Sleep(time.Millisecond)
				}
			})
			if err != nil {
				return err
			}
			if len(received) != 0 {
				t.Fatal("duplicate callback")
			}
			return nil
		})
		if err != nil {
			t.Fatal(cycle, err)
		}
		counts, err := bridge.Counts(t.Context())
		if err != nil || counts["pending"] != initial["pending"]+7*int64(cycle) {
			t.Fatal("unexpected durable job count", cycle, counts, err)
		}
		if cycle == 1 || time.Now().After(next) || time.Since(start) >= duration {
			t.Logf("cycles=%d packets=%d elapsed=%s", cycle, cycle*16, time.Since(start).Round(time.Second))
			next = time.Now().Add(5 * time.Minute)
		}
		if time.Since(start) >= duration {
			return
		}
		time.Sleep(3 * time.Second)
	}
}
