package devicestore

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	native "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	"go.mau.fi/util/dbutil"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

var ErrEvidence = errors.New("native inbox evidence unavailable or inconsistent")

// Inbox exists only inside the owned callback. No SDK plaintext is retained
// by this adapter after the bridge confirms a durable handoff.
type Inbox struct {
	store.EventBuffer
	self, lid  types.JID
	db         *dbutil.Database
	owned      context.Context
	aead       cipher.AEAD
	mac        []byte
	wake       chan struct{}
	liveAfter  *int64
	lastWarned int64 // single inbox reader only
}

type record struct {
	Envelope wm.EventBufferEnvelope
	Padded   []byte
}
type inboxTx struct{}

// WithInbox shares one dbutil handle between the SDK's ratchet writes, SDK
// buffer marker and encrypted envelope. Never create a second transaction
// wrapper around the same sql.DB: the transaction context is handle-specific.
func WithInbox(ctx context.Context, bridge *postgres.Store, account, dsn string, expected, key [32]byte, run func(context.Context, *Session, *Inbox, *postgres.RuntimeLease) error) error {
	if run == nil {
		return ErrIdentity
	}
	return ownInbox(ctx, bridge, account, dsn, expected, key, func(owned context.Context, l *postgres.RuntimeLease, load inboxLoader) error {
		s, b, err := load()
		if err != nil {
			return err
		}
		return run(owned, s, b, l)
	})
}

type inboxLoader func() (*Session, *Inbox, error)

func ownInbox(ctx context.Context, bridge *postgres.Store, account, dsn string, expected, key [32]byte, run func(context.Context, *postgres.RuntimeLease, inboxLoader) error) error {
	if bridge == nil || run == nil || expected == [32]byte{} || key == [32]byte{} || bridge.VerifyIdentity(ctx, account, key) != nil {
		return ErrIdentity
	}
	return withOwnership(ctx, bridge, account, dsn, func(owned context.Context, l *postgres.RuntimeLease, c *deviceStore, check func() error) error {
		return ownedInbox(owned, l, c, check, account, expected, key, run)
	})
}

// Pairing can enter the encrypted inbox without releasing either lease.
func ownedInbox(owned context.Context, l *postgres.RuntimeLease, c *deviceStore, check func() error, account string, expected, key [32]byte, run func(context.Context, *postgres.RuntimeLease, inboxLoader) error) error {
	if verifyInbox(owned, c.raw) != nil || verifyPendingSync(owned, c.raw) != nil {
		return ErrSchema
	}
	material, err := hkdf.Key(sha256.New, key[:], expected[:], "bifrost:inbox:v1:"+account, 64)
	if err != nil {
		return ErrEvidence
	}
	block, err := aes.NewCipher(material[:32])
	if err != nil {
		return ErrEvidence
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return ErrEvidence
	}
	return run(owned, l, func() (*Session, *Inbox, error) {
		s, err := loadSession(owned, l, c, check, expected)
		if err != nil {
			return nil, nil, err
		}
		if err = l.EnableNativeMedia(owned, expected, key); err != nil {
			return nil, nil, err
		}
		b := &Inbox{self: s.Device.GetJID(), lid: s.Device.GetLID(), wake: make(chan struct{}, 1), EventBuffer: s.Device.EventBuffer, db: c.wrapped, owned: owned, aead: aead, mac: material[32:]}
		s.Device.EventBuffer = b
		return s, b, nil
	})
}
func (b *Inbox) DoDecryptionTxn(ctx context.Context, fn func(context.Context) error) error {
	if b.owned.Err() != nil {
		return ErrLease
	}
	return b.EventBuffer.DoDecryptionTxn(ctx, func(tx context.Context) error {
		if err := fn(context.WithValue(tx, inboxTx{}, b)); err != nil {
			return err
		}
		return context.Cause(b.owned)
	})
}

// The SDK clears its marker after processing protocol parts and dispatching
// the event. The independent encrypted inbox remains until durable admission.
func (b *Inbox) ClearBufferedEventPlaintext(ctx context.Context, hash [32]byte) error {
	if b.owned.Err() != nil {
		return ErrLease
	}
	err := b.EventBuffer.ClearBufferedEventPlaintext(ctx, hash)
	if err == nil {
		select {
		case b.wake <- struct{}{}:
		default:
		}
	}
	return err
}
func (b *Inbox) binding(hash [32]byte, e wm.EventBufferEnvelope) ([]byte, error) {
	if e.Info.ID == "" || e.Info.Chat.IsEmpty() || e.Info.Sender.IsEmpty() || e.Info.Timestamp.Unix() <= 0 || e.Version != 2 || e.ChildIndex < 0 || e.Type == "" {
		return nil, ErrEvidence
	}
	data, err := json.Marshal(e)
	if err != nil {
		return nil, ErrEvidence
	}
	mac := hmac.New(sha256.New, b.mac)
	mac.Write(hash[:])
	mac.Write(data)
	return mac.Sum(nil), nil
}
func (b *Inbox) PutBufferedEvent(ctx context.Context, hash [32]byte, padded []byte, ts time.Time) error {
	e, ok := wm.EventBufferEnvelopeFromContext(ctx)
	if !ok || !ts.Equal(e.Info.Timestamp) {
		return ErrEvidence
	}
	return b.stage(ctx, hash, record{e, padded})
}
func (b *Inbox) stage(ctx context.Context, hash [32]byte, r record) error {
	if ctx.Value(inboxTx{}) != b || b.owned.Err() != nil || len(r.Padded) == 0 || len(r.Padded) > 1<<20 {
		return ErrEvidence
	}
	tag, err := b.binding(hash, r.Envelope)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(r)
	if err != nil || len(raw)+b.aead.Overhead() > 1<<20 {
		return ErrEvidence
	}
	sealed := b.aead.Seal(nil, nil, raw, tag)
	if err = b.EventBuffer.PutBufferedEvent(ctx, hash, tag, r.Envelope.Info.Timestamp); err != nil {
		return ErrEvidence
	}
	if _, err = b.db.Exec(ctx, `INSERT INTO bifrost_inbox(hash,binding,sealed) VALUES($1,$2,$3)`, hash[:], tag, sealed); err != nil {
		return ErrEvidence
	}
	return nil
}
func (b *Inbox) open(hash [32]byte, tag, sealed []byte) (record, error) {
	var r record
	raw, err := b.aead.Open(nil, nil, sealed, tag)
	if err != nil || json.Unmarshal(raw, &r) != nil || len(r.Padded) == 0 {
		return record{}, ErrEvidence
	}
	want, err := b.binding(hash, r.Envelope)
	if err != nil || !hmac.Equal(want, tag) {
		return record{}, ErrEvidence
	}
	return r, nil
}
func (b *Inbox) GetBufferedEvent(ctx context.Context, hash [32]byte) (*store.BufferedEvent, error) {
	e, ok := wm.EventBufferEnvelopeFromContext(ctx)
	if !ok {
		return nil, ErrEvidence
	}
	return b.lookup(ctx, hash, e)
}
func (b *Inbox) lookup(ctx context.Context, hash [32]byte, e wm.EventBufferEnvelope) (*store.BufferedEvent, error) {
	if b.owned.Err() != nil {
		return nil, ErrLease
	}
	var entry *store.BufferedEvent
	err := b.db.DoTxn(ctx, nil, func(tx context.Context) error {
		var err error
		entry, err = b.EventBuffer.GetBufferedEvent(tx, hash)
		if err != nil {
			return ErrEvidence
		}
		var tag, sealed []byte
		err = b.db.QueryRow(tx, `SELECT binding,sealed FROM bifrost_inbox WHERE hash=$1`, hash[:]).Scan(&tag, &sealed)
		if errors.Is(err, sql.ErrNoRows) && entry == nil {
			return nil
		}
		want, bindErr := b.binding(hash, e)
		if err != nil || bindErr != nil || !hmac.Equal(want, tag) {
			return ErrEvidence
		}
		if entry == nil {
			entry = &store.BufferedEvent{ServerTime: e.Info.Timestamp}
		}
		if entry.Plaintext != nil && !hmac.Equal(entry.Plaintext, tag) {
			return ErrEvidence
		}
		if sealed == nil {
			if entry.Plaintext != nil {
				return ErrEvidence
			}
			return nil
		}
		r, err := b.open(hash, tag, sealed)
		if err != nil {
			return err
		}
		if entry.Plaintext != nil {
			entry.Plaintext = r.Padded
		}
		return nil
	})
	if err != nil {
		return nil, ErrEvidence
	}
	return entry, nil
}

func (r record) event() (*events.Message, error) {
	n := len(r.Padded)
	if n == 0 {
		return nil, ErrEvidence
	}
	pad := int(r.Padded[n-1])
	if pad == 0 || pad >= n || !bytes.Equal(r.Padded[n-pad:], bytes.Repeat([]byte{byte(pad)}, pad)) {
		return nil, ErrEvidence
	}
	var m waE2E.Message
	if proto.Unmarshal(r.Padded[:n-pad], &m) != nil {
		return nil, ErrEvidence
	}
	return (&events.Message{Info: r.Envelope.Info, RawMessage: &m}).UnwrapRaw(), nil
}

// Handoff transfers the oldest encrypted envelope. admit must only return nil
// after an independent durable commit (or confirmed duplicate). An error,
// cancellation or crash retains the ciphertext. Do not run network I/O here.
func (b *Inbox) Handoff(ctx context.Context, admit func(context.Context, *events.Message) error) (bool, error) {
	return b.handoff(ctx, admit, nil)
}

// One scan per drain. Restart at the oldest retained row on every wake so a
// late transaction commit or a new generation cannot be skipped by a cursor.
type inboxScan struct {
	after  int64
	held   map[types.JID]bool
	status map[types.JID]bool
}

func (s *inboxScan) hold(i types.MessageInfo, force bool) bool {
	chat := i.Chat.ToNonAD()
	var alt types.JID
	held := s.held
	if chat == types.StatusBroadcastJID {
		if s.status == nil {
			s.status = make(map[types.JID]bool)
		}
		held = s.status
		chat, alt = i.Sender.ToNonAD(), i.SenderAlt.ToNonAD()
	} else if !i.IsGroup {
		alt = i.SenderAlt.ToNonAD()
		if i.IsFromMe {
			alt = i.RecipientAlt.ToNonAD()
		}
	}
	if !force && !held[chat] && !held[alt] {
		return false
	}
	held[chat] = true
	if !alt.IsEmpty() {
		held[alt] = true
	}
	return true
}

func (b *Inbox) handoff(ctx context.Context, admit func(context.Context, *events.Message) error, scan *inboxScan) (more bool, failure error) {
	// Never log an underlying error: it may contain a JID, payload or SQL.
	var seq int64
	stage := "ownership"
	if scan != nil {
		defer func() {
			if failure != nil && ctx.Err() == nil {
				logBlocked(ctx, slog.Default(), seq, stage, failure)
			}
		}()
	}
	if b.owned.Err() != nil || admit == nil {
		return false, ErrLease
	}
	var after int64
	if scan != nil {
		after = scan.after
	}
	var hash, tag, sealed []byte
	stage = "read"
	err := b.db.QueryRow(ctx, `SELECT seq,hash,binding,sealed FROM bifrost_inbox WHERE sealed IS NOT NULL AND seq>$1 ORDER BY seq LIMIT 1`, after).Scan(&seq, &hash, &tag, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil || len(hash) != 32 {
		return false, ErrEvidence
	}
	stage = "open"
	r, err := b.open([32]byte(hash), tag, sealed)
	if err != nil {
		return false, err
	}
	stage = "decode"
	evt, err := r.event()
	if err != nil {
		return false, err
	}
	stage = "distribution"
	distribution := evt.Message.GetSenderKeyDistributionMessage() != nil
	setupOnly := distribution && standaloneDistribution(r.Envelope.Type, evt)
	live := b.liveAfter != nil && seq > *b.liveAfter
	if live || distribution {
		stage = "sdk-marker"
		marker, err := b.EventBuffer.GetBufferedEvent(ctx, [32]byte(hash))
		if err != nil || marker == nil {
			return false, ErrEvidence
		}
		if marker.Plaintext != nil {
			if !live || !hmac.Equal(marker.Plaintext, tag) {
				return false, ErrEvidence
			}
			return false, nil // SDK still handling this child; never pass the head.
		}
	}
	if distribution && !setupOnly {
		stage = "distribution"
		content := native.CompletedGroupContent(r.Envelope, evt.RawMessage)
		if evt.RawMessage != evt.Message || content == nil {
			return false, ErrEvidence
		}
		evt.Message, evt.RawMessage = content, content
	}
	share := evt.Message.GetProtocolMessage().GetAppStateSyncKeyShare() != nil
	pending := b.pendingSync(evt)
	if !share && !pending && !setupOnly {
		if scan != nil && evt.Info.Category != "peer" && scan.hold(evt.Info, false) {
			scan.after = seq
			return true, nil
		}
		stage = "admission"
		if err = admit(ctx, evt); err != nil {
			if scan != nil && err == native.ErrUnsupportedContent {
				scan.hold(evt.Info, true)
				scan.after = seq
				if seq > b.lastWarned {
					b.lastWarned = seq
					slog.WarnContext(ctx, "unsupported native chat content retained; conversation held", "sequence", seq)
				}
				return true, nil
			}
			return false, err
		}
	}
	stage = "commit"
	err = b.db.DoTxn(ctx, nil, func(tx context.Context) error {
		if b.owned.Err() != nil {
			return ErrLease
		}
		if pending {
			// Keep the original AEAD bytes; the immutable marker retains sequence,
			// hash and binding. A failed insert must leave the head unchanged.
			if _, err := b.db.Exec(tx, `INSERT INTO bifrost_pending_sync(hash,sealed) VALUES($1,$2)`, hash, sealed); err != nil {
				return ErrEvidence
			}
		}
		if share {
			if err := b.checkKeyShare(tx, evt, live); err != nil {
				return err
			}
		}
		if err := b.EventBuffer.ClearBufferedEventPlaintext(tx, [32]byte(hash)); err != nil {
			return ErrEvidence
		}
		result, err := b.db.Exec(tx, `UPDATE bifrost_inbox SET sealed=NULL WHERE hash=$1 AND binding=$2 AND sealed=$3`, hash, tag, sealed)
		if err != nil {
			return ErrEvidence
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return ErrEvidence
		}
		return context.Cause(b.owned)
	})
	if share && live && errors.Is(err, sql.ErrNoRows) {
		// App-state persistence runs asynchronously after SDK dispatch. Retry
		// the same head on the next wake or periodic scan; never race its write.
		return false, nil
	}
	return err == nil, err
}

func logBlocked(ctx context.Context, logger *slog.Logger, seq int64, stage string, failure error) {
	reason := "other"
	switch {
	case errors.Is(failure, ErrLease):
		reason = "lease"
	case errors.Is(failure, ErrEvidence):
		reason = "evidence"
	case errors.Is(failure, delivery.ErrUnsupported):
		reason = "unsupported"
	case errors.Is(failure, delivery.ErrInvalid):
		reason = "invalid"
	case errors.Is(failure, delivery.ErrIncomplete):
		reason = "incomplete"
	}
	logger.ErrorContext(ctx, "native inbox handoff failed", "sequence", seq, "stage", stage, "reason", reason)
}
