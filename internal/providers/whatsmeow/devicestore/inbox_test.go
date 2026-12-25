package devicestore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	native "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func testInbox(t *testing.T, bridge *postgres.Store, account, dsn string, fp [32]byte) {
	t.Helper()
	ctx := t.Context()
	hash := [32]byte{7}
	peer := types.NewJID("12025550124", types.DefaultUserServer)
	e := wm.EventBufferEnvelope{Type: "msg", Version: 2, Info: types.MessageInfo{ID: "fixture-packet", Timestamp: time.Now().UTC().Truncate(time.Second), MessageSource: types.MessageSource{Sender: peer, Chat: peer}}}
	payload, err := proto.Marshal(&waE2E.Message{Conversation: proto.String("private fixture payload")})
	if err != nil {
		t.Fatal(err)
	}
	r := record{Envelope: e, Padded: append(payload, 1)}
	crash := errors.New("simulated interruption")
	var retired *Inbox
	for pass := range 2 {
		err = WithInbox(ctx, bridge, account, dsn, fp, [32]byte{1}, func(owned context.Context, s *Session, b *Inbox, l *postgres.RuntimeLease) error {
			if pass == 0 {
				if s.Device.EventBuffer != b || b.stage(owned, hash, r) != ErrEvidence {
					t.Fatal("staging outside decryption")
				}
				if err := b.DoDecryptionTxn(owned, func(tx context.Context) error {
					if err := b.stage(tx, hash, r); err != nil {
						return err
					}
					return crash
				}); err != crash {
					t.Fatal(err)
				}
				if got, err := b.lookup(owned, hash, e); err != nil || got != nil {
					t.Fatal("partial packet survived rollback", err)
				}
				if err := b.DoDecryptionTxn(owned, func(tx context.Context) error { return b.stage(tx, hash, r) }); err != nil {
					t.Fatal(err)
				}
				marker, err := b.EventBuffer.GetBufferedEvent(owned, hash)
				if err != nil || marker == nil || len(marker.Plaintext) != 32 || bytes.Contains(marker.Plaintext, payload) {
					t.Fatal("SDK retained plaintext", err)
				}
				got, err := b.lookup(owned, hash, e)
				if err != nil || got == nil || !bytes.Equal(got.Plaintext, r.Padded) {
					t.Fatal("could not recover packet", err)
				}
				wrong := e
				wrong.Info.ID = "changed"
				if _, err = b.lookup(owned, hash, wrong); err != ErrEvidence {
					t.Fatal("envelope mismatch", err)
				}
				if err = b.ClearBufferedEventPlaintext(owned, hash); err != nil {
					t.Fatal(err)
				}
				retired = b
			} else if retired.owned.Err() == nil {
				t.Fatal("prior inbox still owned")
			}
			done, err := b.Handoff(owned, func(admitCtx context.Context, msg *events.Message) error {
				n, err := native.Text(msg, s.Device.GetJID(), s.Device.GetLID())
				if err != nil {
					return err
				}
				inserted, err := l.AdmitNativeText(admitCtx, fp, "fixture-session", n)
				if err != nil {
					return err
				}
				if inserted != (pass == 0) {
					t.Fatal("lost or duplicate job")
				}
				if pass == 0 {
					return crash
				}
				return nil
			})
			if pass == 0 {
				if done || err != crash {
					t.Fatal("missing crash", err)
				}
				return nil
			}
			if !done || err != nil {
				t.Fatal("recovery", err)
			}
			var gone bool
			if err = b.db.QueryRow(owned, "SELECT sealed IS NULL FROM bifrost_inbox WHERE hash=$1", hash[:]).Scan(&gone); err != nil || !gone {
				t.Fatal("retained committed payload", err)
			}
			if done, err = b.Handoff(owned, func(context.Context, *events.Message) error { return crash }); done || err != nil {
				t.Fatal("repeated completed handoff", err)
			}
			t.Run("sync-staging", func(t *testing.T) { testSyncStaging(t, owned, b, s) })
			t.Run("key-share", func(t *testing.T) { testKeyShare(t, owned, b, s) })
			t.Run("sdk-protocol", func(t *testing.T) { testProtocol(t, owned, b, s) })
			receiver := native.Receiver{Store: l, Session: "fixture-session", Fingerprint: fp, Self: s.Device.GetJID(), LID: s.Device.GetLID()}
			stage := func(id string, h byte, m *waE2E.Message) {
				data, err := proto.Marshal(m)
				if err != nil {
					t.Fatal(err)
				}
				envelope := e
				envelope.Info.ID = id
				if err = b.DoDecryptionTxn(owned, func(tx context.Context) error {
					return b.stage(tx, [32]byte{h}, record{Envelope: envelope, Padded: append(data, 1)})
				}); err != nil {
					t.Fatal(err)
				}
				if err = b.ClearBufferedEventPlaintext(owned, [32]byte{h}); err != nil {
					t.Fatal(err)
				}
			}
			originalSource := e.Info.MessageSource
			e.Info.MessageSource = types.MessageSource{Chat: types.NewJID("123", types.GroupServer), Sender: peer, IsGroup: true}
			stage("member-label", 84, &waE2E.Message{MessageContextInfo: &waE2E.MessageContextInfo{MessageSecret: []byte("fixture")}, ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_GROUP_MEMBER_LABEL_CHANGE.Enum(), MemberLabel: &waE2E.MemberLabel{Label: proto.String("fixture")}}})
			if done, err = b.Handoff(owned, receiver.Admit); !done || err != nil {
				t.Fatal("group label handoff", err)
			}
			e.Info.MessageSource = originalSource
			stage("location", 8, &waE2E.Message{LocationMessage: &waE2E.LocationMessage{DegreesLatitude: proto.Float64(1), DegreesLongitude: proto.Float64(2)}})
			if done, err = b.Handoff(owned, receiver.Admit); !done || err != nil {
				t.Fatal("location handoff", err)
			}
			photo := &waE2E.ImageMessage{Mimetype: proto.String("image/jpeg"), DirectPath: proto.String("/private?token=fixture"), FileLength: proto.Uint64(10), MediaKey: bytes.Repeat([]byte{3}, 32), FileSHA256: bytes.Repeat([]byte{4}, 32), FileEncSHA256: bytes.Repeat([]byte{5}, 32)}
			stage("photo", 10, &waE2E.Message{ImageMessage: photo})
			if done, err = b.Handoff(owned, receiver.Admit); !done || err != nil {
				t.Fatal("photo handoff", err)
			}
			info := e.Info
			info.ID = "photo"
			for _, chat := range []types.JID{peer, types.StatusBroadcastJID} {
				info.Chat = chat
				msg := &events.Message{Info: info, Message: &waE2E.Message{ImageMessage: photo}}
				for range 2 {
					if err = receiver.Admit(owned, msg); err != nil {
						t.Fatal("replay", err)
					}
				}
				photo.MediaKey[0]++
				if err = receiver.Admit(owned, msg); err == nil {
					t.Fatal("changed key accepted")
				}
				photo.MediaKey[0]--
				saved, ok, err := l.NativeMedia(owned, receiver.Session, identity.Normalize(chat.String()), info.ID)
				if err != nil || !ok || !bytes.Equal(saved.Key, photo.MediaKey) {
					t.Fatal("descriptor lost", err)
				}
			}
			// Multicast content and private media must not hold later messages.
			e.Info.MessageSource = types.MessageSource{Chat: types.NewJID("123", types.GroupServer), Sender: peer, IsGroup: true}
			e.Info.Multicast = true
			stage("multicast", 87, &waE2E.Message{VideoMessage: &waE2E.VideoMessage{}, MessageContextInfo: &waE2E.MessageContextInfo{}})
			e.Info.Multicast = false
			e.Info.Edit = types.EditAttributeMessageEdit
			stage("unsupported-reaction", 88, &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Text: proto.String("👍")}})
			e.Info.Edit = ""
			stage("group-follow-up", 89, &waE2E.Message{Conversation: proto.String("next")})
			e.Info.MessageSource = originalSource
			original := e.Info.MessageSource
			lid := types.NewJID("987654321", types.HiddenUserServer)
			other := types.NewJID("12025550128", types.DefaultUserServer)
			e.Info.MessageSource = types.MessageSource{Chat: lid, Sender: lid, SenderAlt: other}
			stage("private", 83, &waE2E.Message{ViewOnceMessageV2: &waE2E.FutureProofMessage{Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{}}}})
			stage("template", 81, &waE2E.Message{TemplateMessage: &waE2E.TemplateMessage{TemplateID: proto.String("fixture")}})
			e.Info.MessageSource = types.MessageSource{Chat: other, Sender: other}
			stage("follow-up", 82, &waE2E.Message{Conversation: proto.String("follow-up")})
			e.Info.MessageSource = original
			var preview []string
			if err := b.inspect(owned, s.Check, func(_ int64, result string) error { preview = append(preview, result); return nil }); err != nil || !slices.Equal(preview, []string{"ignore", "ignore", "validated", "ignore", "ignore", "validated"}) {
				t.Fatal(preview, err)
			}
			var delivered []string
			for range 2 {
				started := false
				err = b.serve(owned, s.Check, func(ctx context.Context, msg *events.Message) error {
					err := receiver.Admit(ctx, msg)
					if err == nil {
						delivered = append(delivered, msg.Info.ID)
					}
					return err
				}, func(context.Context) error { started = true; return nil })
				if err != nil || !started {
					t.Fatal("template prevented startup", err)
				}
				if !slices.Equal(delivered, []string{"group-follow-up", "follow-up"}) {
					t.Fatal(delivered)
				}
				for _, h := range []byte{81, 82, 83, 87, 88, 89} {
					hash := [32]byte{h}
					var sealed bool
					if err = b.db.QueryRow(owned, `SELECT sealed IS NOT NULL FROM bifrost_inbox WHERE hash=$1`, hash[:]).Scan(&sealed); err != nil || sealed {
						t.Fatal("expected marker without payload", err)
					}
				}
			}
			// A parser rejection cannot establish SDK completion. Simulate an
			// interrupted row on replay, then let the SDK finish it.
			pendingHash := [32]byte{124}
			mixed, err := proto.Marshal(&waE2E.Message{ImageMessage: &waE2E.ImageMessage{}, Conversation: proto.String("conflict")})
			if err != nil {
				t.Fatal(err)
			}
			pendingEnvelope := e
			pendingEnvelope.Info.ID = "pending-rejection"
			if err = b.DoDecryptionTxn(owned, func(tx context.Context) error {
				return b.stage(tx, pendingHash, record{Envelope: pendingEnvelope, Padded: append(mixed, 1)})
			}); err != nil {
				t.Fatal(err)
			}
			cutoff := b.liveAfter
			b.liveAfter = nil
			reader := &inboxReader{}
			if more, err := b.handoff(owned, receiver.Admit, reader); err != nil || more || !reader.waiting || len(reader.isolated) != 0 {
				t.Fatal("passed unfinished SDK work", more, err)
			}
			if err = b.ClearBufferedEventPlaintext(owned, pendingHash); err != nil {
				t.Fatal(err)
			}
			if more, err := b.handoff(owned, receiver.Admit, reader); err != nil || !more || reader.waiting || len(reader.isolated) != 1 {
				t.Fatal("failed to isolate completed SDK work", more, err)
			}
			if more, err := b.Handoff(owned, func(_ context.Context, msg *events.Message) error {
				if msg.Info.ID != "pending-rejection" {
					return ErrEvidence
				}
				return native.ErrUnsupportedContent
			}); err != nil || !more {
				t.Fatal("fixture disposition", more, err)
			}
			b.liveAfter = cutoff
			stage("startup", 11, &waE2E.Message{Conversation: proto.String("startup")})
			active, stop := context.WithTimeout(owned, 5*time.Second)
			defer stop()
			b.health = new(InboxHealth)
			admitted := make(chan string, 2)
			err = b.serve(active, s.Check, func(call context.Context, msg *events.Message) error {
				if err := receiver.Admit(call, msg); err != nil {
					return err
				}
				admitted <- msg.Info.ID
				return nil
			}, func(work context.Context) error {
				select {
				case id := <-admitted:
					if id != "startup" {
						t.Fatal(id)
					}
				default:
					t.Fatal("started before replay")
				}
				stage("live", 12, &waE2E.Message{Conversation: proto.String("live")})
				select {
				case id := <-admitted:
					if id != "live" {
						t.Fatal(id)
					}
				case <-work.Done():
					t.Fatal("missed handoff", context.Cause(work))
				}
				stage("unsupported", 9, &waE2E.Message{ImageMessage: &waE2E.ImageMessage{}})
				stage("same-chat-after-image", 85, &waE2E.Message{Conversation: proto.String("follow-up")})
				independent := types.NewJID("12025550129", types.DefaultUserServer)
				e.Info.MessageSource = types.MessageSource{Chat: independent, Sender: independent}
				stage("after-image", 13, &waE2E.Message{Conversation: proto.String("independent")})
				for _, want := range []string{"same-chat-after-image", "after-image"} {
					select {
					case id := <-admitted:
						if id != want {
							t.Fatal(id)
						}
					case <-work.Done():
						t.Fatal("image blocked traffic")
					}
				}
				stage("ambiguous", 14, &waE2E.Message{ImageMessage: &waE2E.ImageMessage{}, Conversation: proto.String("conflict")})
				stage("same-after-ambiguous", 120, &waE2E.Message{Conversation: proto.String("same chat")})
				stage("ambiguous-two", 121, &waE2E.Message{ImageMessage: &waE2E.ImageMessage{}, Conversation: proto.String("mixed")})
				e.Info.MessageSource = original
				stage("other-after-ambiguous", 122, &waE2E.Message{Conversation: proto.String("other chat")})
				for _, want := range []string{"same-after-ambiguous", "other-after-ambiguous"} {
					select {
					case got := <-admitted:
						if got != want {
							t.Fatal("unexpected admission", got, want)
						}
					case <-work.Done():
						t.Fatal("isolated packet blocked valid traffic", context.Cause(work))
					}
				}
				if b.health.Blocked() || b.health.Isolated() != 2 {
					t.Fatal("wrong live isolation status")
				}
				// Wait for the final marker commit before stopping this generation.
				for {
					var cleared bool
					h := [32]byte{122}
					if err := b.db.QueryRow(work, `SELECT sealed IS NULL FROM bifrost_inbox WHERE hash=$1`, h[:]).Scan(&cleared); err != nil {
						return err
					}
					if cleared {
						break
					}
					time.Sleep(time.Millisecond)
				}
				return nil
			})
			if err != nil {
				t.Fatal("worker cancelled on ambiguous input", err)
			}
			// Simulate the SDK aging out a completed marker before restart.
			h := [32]byte{14}
			if res, err := b.db.Exec(owned, `DELETE FROM whatsmeow_event_buffer WHERE ciphertext_hash=$1 AND plaintext IS NULL`, h[:]); err != nil {
				t.Fatal(err)
			} else if n, err := res.RowsAffected(); err != nil || n != 1 {
				t.Fatal("missing marker fixture", err)
			}
			b.liveAfter = nil
			stage("replay-tail", 123, &waE2E.Message{Conversation: proto.String("eligible on startup")})
			var attempts atomic.Int32
			err = b.serve(active, s.Check, func(ctx context.Context, e *events.Message) error { attempts.Add(1); return receiver.Admit(ctx, e) }, func(work context.Context) error {
				if b.health.Blocked() || b.health.Isolated() != 2 || attempts.Load() != 3 {
					t.Fatal("restart lost isolated rows or failed to drain eligible tail", attempts.Load(), b.health.Isolated())
				}
				for range 100 {
					select {
					case b.wake <- struct{}{}:
					case <-work.Done():
						t.Fatal("worker stopped during wake burst")
					}
				}
				return nil
			})
			if err != nil || attempts.Load() != 3 {
				t.Fatal("retried held head on wake", err, attempts.Load())
			}
			for _, failure := range []error{delivery.ErrInvalid, delivery.ErrUnsupported, ErrLease, ErrEvidence, identity.ErrConflict, fmt.Errorf("wrapped: %w", native.ErrUnsupportedContent)} {
				err = b.serve(active, s.Check, func(context.Context, *events.Message) error { return failure }, func(context.Context) error { t.Fatal("started after failed execution"); return nil })
				if err != ErrInboxBlocked {
					t.Fatal("did not stop after failed execution", err)
				}
			}
			e.Info.MessageSource = original
			stage("inspect-tail", 86, &waE2E.Message{Conversation: proto.String("not logged")})
			for range 2 {
				var got []string
				if err := b.inspect(owned, s.Check, func(_ int64, result string) error { got = append(got, result); return nil }); err != nil || !slices.Equal(got, []string{"validation-failed", "validation-failed", "validated"}) {
					t.Fatal("offline scan", got, err)
				}
			}
			for range 2 {
				if done, err = b.Handoff(owned, receiver.Admit); done || err == nil {
					t.Fatal("unsupported head lost")
				}
			}
			// Simulate a replacement reader able to disposition the fixture
			// head. Never bypass it or clear the flag on a failed attempt.
			var replayed []string
			err = b.serve(active, s.Check, func(ctx context.Context, msg *events.Message) error {
				replayed = append(replayed, msg.Info.ID)
				if msg.Info.ID == "ambiguous" || msg.Info.ID == "ambiguous-two" {
					return native.ErrUnsupportedContent
				}
				return receiver.Admit(ctx, msg)
			}, func(context.Context) error {
				if b.health.Blocked() || b.health.Isolated() != 0 || !slices.Equal(replayed, []string{"ambiguous", "ambiguous-two", "inspect-tail"}) {
					t.Fatal("ordered recovery failed", replayed)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestBlockedDiagnosticRedaction(t *testing.T) {
	for _, tc := range []struct {
		err    error
		reason string
	}{
		{errors.New("private SQL and payload"), "other"},
		{fmt.Errorf("private source: %w", identity.ErrConflict), "identity-conflict"},
		{fmt.Errorf("private sender: %w", delivery.ErrUnsupported), "unsupported"},
		{ErrEvidence, "evidence"}, {ErrLease, "lease"}, {delivery.ErrInvalid, "invalid"}, {delivery.ErrIncomplete, "incomplete"},
	} {
		var buf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		}}))
		logBlocked(t.Context(), logger, 41, "admission", tc.err)
		if buf.String() != `level=ERROR msg="native inbox handoff failed" sequence=41 stage=admission reason=`+tc.reason+"\n" {
			t.Fatal("unexpected diagnostic fields")
		}
	}
}
