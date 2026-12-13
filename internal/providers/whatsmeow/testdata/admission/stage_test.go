// Isolated single-device admission probe, not a runtime schema or key policy.
package whatsmeow

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	"go.mau.fi/util/dbutil"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"google.golang.org/protobuf/proto"
)

const stageDDL = `CREATE TABLE history_writer (
 singleton boolean PRIMARY KEY CHECK (singleton), epoch bigint NOT NULL
);
INSERT INTO history_writer VALUES (true, 1);
CREATE TABLE history_inbox (
 seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 hash bytea NOT NULL UNIQUE CHECK (octet_length(hash)=32),
 binding bytea NOT NULL CHECK (octet_length(binding)=32),
 sealed bytea CHECK (octet_length(sealed) BETWEEN 28 AND 1048576)
)`

var errEvidence = errors.New("missing or inconsistent history evidence")

type historyInbox struct {
	store.EventBuffer
	db     *dbutil.Database
	aead   cipher.AEAD
	macKey []byte
	epoch  int64
}

type historyRecord struct {
	Envelope EventBufferEnvelope
	Padded   []byte
}

// Child processes inherit only the temporary fixture key for this test.
// Real ownership, key provisioning and rotation are outside this experiment.
func openHistoryInbox(t *testing.T, dsn, generation string) (*Client, *historyInbox) {
	t.Helper()
	return openInboxEpoch(t, dsn, generation, 1)
}

func openInboxEpoch(t *testing.T, dsn, generation string, epoch int64) (*Client, *historyInbox) {
	t.Helper()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("device configuration")
	}
	db, err := dbutil.NewWithDB(stdlib.OpenDB(*cfg), "postgres")
	if err != nil {
		t.Fatal(err)
	}
	container := sqlstore.NewWithWrappedDB(db, nil)
	t.Cleanup(func() { container.Close() })
	c := loadInbound(t, container, fixtureDeviceID())
	scope := "fixture-account/" + c.Store.GetJID().String() + "/" + generation
	secret := os.Getenv("BIFROST_PROBE_STAGE_KEY")
	if secret == "" {
		t.Fatal("missing synthetic stage key")
	}
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, "stage-v1/"+scope, 64)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key[:32])
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		t.Fatal(err)
	}
	b := &historyInbox{EventBuffer: c.Store.EventBuffer, db: db, aead: aead, macKey: key[32:], epoch: epoch}
	c.Store.EventBuffer = b
	c.EnableEventBufferEnvelope = true
	return c, b
}

var errRetired = errors.New("retired inbox writer")

// One device per schema. Serialize before decryption, not just before INSERT:
// a sequence value allocated by an uncommitted transaction is not a visible head.
func (b *historyInbox) lockWriter(ctx context.Context) error {
	var epoch int64
	if err := b.db.QueryRow(ctx, `SELECT epoch FROM history_writer WHERE singleton FOR UPDATE`).Scan(&epoch); err != nil {
		return err
	}
	if epoch != b.epoch {
		return errRetired
	}
	return nil
}

func (b *historyInbox) DoDecryptionTxn(ctx context.Context, fn func(context.Context) error) error {
	return b.EventBuffer.DoDecryptionTxn(ctx, func(tx context.Context) error {
		if err := b.lockWriter(tx); err != nil {
			return err
		}
		return fn(tx)
	})
}

func (b *historyInbox) owned(ctx context.Context, fn func(context.Context) error) error {
	return b.db.DoTxn(ctx, nil, func(tx context.Context) error {
		if err := b.lockWriter(tx); err != nil {
			return err
		}
		return fn(tx)
	})
}

func (b *historyInbox) ClearBufferedEventPlaintext(ctx context.Context, hash [32]byte) error {
	return b.owned(ctx, func(tx context.Context) error { return b.EventBuffer.ClearBufferedEventPlaintext(tx, hash) })
}

func (b *historyInbox) DeleteOldBufferedHashes(ctx context.Context) error {
	return b.owned(ctx, b.EventBuffer.DeleteOldBufferedHashes)
}

func (b *historyInbox) binding(hash [32]byte, e EventBufferEnvelope) ([]byte, error) {
	if e.Info.ID == "" || e.Version != 2 || e.Info.Sender.IsEmpty() || e.Info.Chat.IsEmpty() {
		return nil, errEvidence
	}
	if !isIncomingEdit(e) && (!e.Info.IsFromMe || e.Info.Category != "peer" || e.Info.Edit != "") {
		return nil, errEvidence
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, b.macKey)
	mac.Write(hash[:])
	mac.Write(raw)
	return mac.Sum(nil), nil
}

func (r historyRecord) message() (*waE2E.Message, error) {
	if len(r.Padded) == 0 {
		return nil, errEvidence
	}
	raw, err := unpadMessage(r.Padded, r.Envelope.Version)
	if err != nil {
		return nil, errEvidence
	}
	var msg waE2E.Message
	if proto.Unmarshal(raw, &msg) != nil {
		return nil, errEvidence
	}
	return &msg, nil
}

func (r historyRecord) notification() (*waE2E.HistorySyncNotification, error) {
	msg, err := r.message()
	if err != nil || isIncomingEdit(r.Envelope) || msg.GetProtocolMessage().GetType() != waE2E.ProtocolMessage_HISTORY_SYNC_NOTIFICATION ||
		msg.GetProtocolMessage().GetHistorySyncNotification() == nil {
		return nil, errEvidence
	}
	return msg.GetProtocolMessage().GetHistorySyncNotification(), nil
}

// Only a keyed marker goes into the SDK buffer. The pending inbox owns the
// single encrypted copy, independent of SDK plaintext clearing and expiry.
func (b *historyInbox) PutBufferedEvent(ctx context.Context, hash [32]byte, padded []byte, ts time.Time) error {
	e, ok := EventBufferEnvelopeFromContext(ctx)
	if !ok || !e.Info.Timestamp.Equal(ts) || len(padded) == 0 || len(padded) > 1<<20 {
		return errEvidence
	}
	binding, err := b.binding(hash, e)
	if err != nil {
		return err
	}
	record := historyRecord{e, padded}
	if err = record.validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if len(raw)+b.aead.Overhead() > 1<<20 {
		return errEvidence
	}
	sealed := b.aead.Seal(nil, nil, raw, binding)
	if err = b.EventBuffer.PutBufferedEvent(ctx, hash, binding, ts); err != nil {
		return err
	}
	_, err = b.db.Exec(ctx, `INSERT INTO history_inbox(hash,binding,sealed) VALUES ($1,$2,$3)`, hash[:], binding, sealed)
	return err
}

type historyPacket struct {
	Hash            [32]byte
	Binding, Sealed []byte
}

func (b *historyInbox) open(p historyPacket) (historyRecord, error) {
	var r historyRecord
	raw, err := b.aead.Open(nil, nil, p.Sealed, p.Binding)
	if err != nil || json.Unmarshal(raw, &r) != nil {
		return r, errEvidence
	}
	expected, err := b.binding(p.Hash, r.Envelope)
	if err != nil || !hmac.Equal(expected, p.Binding) {
		return r, errEvidence
	}
	return r, r.validate()
}

func (b *historyInbox) GetBufferedEvent(ctx context.Context, hash [32]byte) (*store.BufferedEvent, error) {
	var entry *store.BufferedEvent
	err := b.owned(ctx, func(tx context.Context) error {
		var err error
		entry, err = b.lookup(tx, hash)
		return err
	})
	return entry, err
}

func (b *historyInbox) lookup(ctx context.Context, hash [32]byte) (*store.BufferedEvent, error) {
	entry, err := b.EventBuffer.GetBufferedEvent(ctx, hash)
	if err != nil || entry == nil {
		return entry, err
	}
	e, ok := EventBufferEnvelopeFromContext(ctx)
	if !ok {
		return nil, errEvidence
	}
	want, err := b.binding(hash, e)
	if err != nil {
		return nil, err
	}
	p := historyPacket{Hash: hash}
	err = b.db.QueryRow(ctx, `SELECT binding,sealed FROM history_inbox WHERE hash=$1`, hash[:]).Scan(&p.Binding, &p.Sealed)
	if err != nil || !hmac.Equal(want, p.Binding) {
		return nil, errEvidence
	}
	if p.Sealed == nil && entry.Plaintext == nil {
		return entry, nil
	}
	r, err := b.open(p)
	if err != nil {
		return nil, err
	}
	if entry.Plaintext != nil {
		if !hmac.Equal(entry.Plaintext, want) {
			return nil, errEvidence
		}
		entry.Plaintext = r.Padded
	}
	return entry, nil
}

// Commit the journal independently, then retire only that exact packet. The
// caller can simulate death after Admit by exiting in afterCommit.
func (b *historyInbox) handoff(ctx context.Context, journal *postgres.Store, bridge *pgx.Conn, afterCommit func() error) error {
	return b.owned(ctx, func(tx context.Context) error {
		var p historyPacket
		var hash []byte
		err := b.db.QueryRow(tx, `SELECT hash,binding,sealed FROM history_inbox
  WHERE sealed IS NOT NULL ORDER BY seq LIMIT 1 FOR UPDATE`).Scan(&hash, &p.Binding, &p.Sealed)
		if err != nil {
			return err
		}
		p.Hash = [32]byte(hash)
		r, err := b.open(p)
		if err != nil {
			return err
		}
		payload, err := json.Marshal(p)
		if err != nil {
			return err
		}
		event := delivery.Event{AccountID: "fixture-account", Kind: "probe-history", Stream: "fixture-history",
			Dedup: "history:" + r.Envelope.Info.ID, Payload: payload}
		if isIncomingEdit(r.Envelope) {
			event.Kind = "probe-edit"
			event.Stream = "fixture-edit:" + r.Envelope.Info.Chat.String()
			event.Dedup = editKey(r.Envelope)
		}
		added, err := journal.Admit(ctx, &event, nil)
		if err != nil {
			return err
		}
		if !added && isIncomingEdit(r.Envelope) {
			if err = b.verifyEdit(ctx, bridge, event, r); err != nil {
				return err
			}
		} else if !added {
			var same bool
			err = bridge.QueryRow(ctx, `SELECT EXISTS(SELECT FROM jobs
   WHERE account_id=$1 AND dedup=$2 AND kind=$3 AND stream=$4 AND payload=$5::jsonb)`,
				event.AccountID, event.Dedup, event.Kind, event.Stream, payload).Scan(&same)
			if err != nil || !same {
				return errEvidence
			}
		}
		if afterCommit != nil {
			if err := afterCommit(); err != nil {
				return err
			}
		}
		if err = b.EventBuffer.ClearBufferedEventPlaintext(tx, p.Hash); err != nil {
			return err
		}
		_, err = b.db.Exec(tx, `UPDATE history_inbox SET sealed=NULL WHERE hash=$1`, hash)
		return err
	})
}
