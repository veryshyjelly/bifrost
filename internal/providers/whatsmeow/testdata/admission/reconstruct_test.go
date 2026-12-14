// Offline task 2.4: the reference is a separate test input, never a way to
// fill missing rows. No production schema, live provider or delivery jobs.
package whatsmeow

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"google.golang.org/protobuf/proto"
)

const indexDDL = `CREATE TABLE probe_observations (
 scope bytea NOT NULL, source text NOT NULL CHECK(source IN ('live','offline','history')),
 sealed bytea NOT NULL, CHECK(octet_length(sealed) BETWEEN 28 AND 65536)
)`

type reconstruction struct {
	*historyInbox
	scope demandScope
}

func (r reconstruction) binding() []byte {
	h := hmac.New(sha256.New, r.macKey)
	s := r.scope
	fmt.Fprintf(h, "history-index-v1/%q/%q/%q/%q", s.Account, s.Session, s.Run, s.Chat.String())
	return h.Sum(nil)
}

// Append all observations so a later duplicate cannot hide a conflict.
func (r reconstruction) record(ctx context.Context, db *pgx.Conn, source string, rows ...*waWeb.WebMessageInfo) error {
	scope := r.binding()
	aad := append(scope, source...)
	_, err := db.CopyFrom(ctx, pgx.Identifier{"probe_observations"}, []string{"scope", "source", "sealed"}, pgx.CopyFromSlice(len(rows), func(i int) ([]any, error) {
		m := rows[i]
		if !validDemandMessage(r.scope, m) {
			return nil, errEvidence
		}
		raw, err := proto.Marshal(m)
		if err != nil {
			return nil, err
		}
		return []any{scope, source, r.aead.Seal(nil, nil, raw, aad)}, nil
	}))
	return err
}

// Compare against a trusted oldest-first reference, including the full
// protobuf, not just a count or timestamp range. Return no partial batch.
func (r reconstruction) verify(ctx context.Context, db *pgx.Conn, reference []*waWeb.WebMessageInfo) ([]*waWeb.WebMessageInfo, error) {
	if len(reference) == 0 || len(reference) > 2000 {
		return nil, errIncomplete
	}
	scope := r.binding()
	rows, err := db.Query(ctx, `SELECT source,sealed FROM probe_observations WHERE scope=$1`, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	messages := make(map[string]*waWeb.WebMessageInfo)
	for rows.Next() {
		var source string
		var sealed []byte
		if err = rows.Scan(&source, &sealed); err != nil {
			return nil, err
		}
		raw, err := r.aead.Open(nil, nil, sealed, append(scope, source...))
		if err != nil {
			return nil, errEvidence
		}
		m := new(waWeb.WebMessageInfo)
		if proto.Unmarshal(raw, m) != nil || !validDemandMessage(r.scope, m) {
			return nil, errEvidence
		}
		id := m.Key.GetID()
		if prev := messages[id]; prev != nil && !proto.Equal(prev, m) {
			return nil, errEvidence
		}
		messages[id] = m
		if len(messages) > len(reference) {
			return nil, errIncomplete
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(messages) != len(reference) {
		return nil, errIncomplete
	}
	batch := make([]*waWeb.WebMessageInfo, len(reference))
	for i, row := range orderFixtureMessages(r.scope, messages) {
		batch[i] = messages[row.ID]
		if !proto.Equal(batch[i], reference[i]) {
			return nil, errIncomplete
		}
	}
	return batch, nil
}

func TestInboxHistoryReconstruction(t *testing.T) {
	ctx := t.Context()
	device, _ := historySchema(t)
	dsn, db := probeSchema(t)
	if _, err := db.Exec(ctx, indexDDL); err != nil {
		t.Fatal(err)
	}
	_, inbox := openHistoryInbox(t, device, "one")
	_, reopened := openHistoryInbox(t, device, "one")
	reader, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close(ctx)
	for _, count := range []int{1, 20, 50, 100, 101, 2000} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			scope := fixtureScope()
			scope.Run = fmt.Sprint(count)
			write := reconstruction{inbox, scope}
			read := reconstruction{reopened, scope}
			reference := make([]*waWeb.WebMessageInfo, count)
			for i := range reference {
				reference[i] = demandRow(i + 1)
			}
			record := func(source string, rows ...*waWeb.WebMessageInfo) {
				t.Helper()
				if err := write.record(ctx, db, source, rows...); err != nil {
					t.Fatal(err)
				}
			}
			refuse := func(want error) {
				t.Helper()
				got, err := read.verify(ctx, reader, reference)
				if got != nil || !errors.Is(err, want) {
					t.Fatal("unexpected reconstruction", len(got), err)
				}
			}
			// The 35+12+3 split is hypothetical, not derived from the live counts.
			for i := count; i > max(0, count-15); i-- {
				source := "live"
				if i > count-3 {
					source = "offline"
				}
				record(source, demandRow(i))
			}
			if count > 15 {
				refuse(errIncomplete)
				var older []*waWeb.WebMessageInfo
				for i := count - 15; i >= 1; i-- {
					older = append(older, demandRow(i))
				}
				record("history", older...)
			}
			record("live", demandRow(count))
			record("history", demandRow(1))
			got, err := read.verify(ctx, reader, reference)
			if err != nil || len(got) != count {
				t.Fatal("failed to reconstruct", err)
			}
			if count == 20 {
				// Reclassifying an observation must invalidate its authentication tag.
				if _, err := db.Exec(ctx, `UPDATE probe_observations SET source='offline' WHERE scope=$1 AND source='live'`, write.binding()); err != nil {
					t.Fatal(err)
				}
				refuse(errEvidence)
			}
			if count != 50 {
				return
			}
			for _, field := range []*string{&read.scope.Account, &read.scope.Session, &read.scope.Run, &read.scope.Chat.User} {
				saved := *field
				*field = "foreign"
				refuse(errIncomplete)
				*field = saved
			}
			// A full count with a different ID, order or body is still incomplete.
			reference[19] = demandRow(51)
			refuse(errIncomplete)
			reference[19] = demandRow(20)
			reference[19].Message.Conversation = proto.String("other")
			refuse(errIncomplete)
			reference[19] = demandRow(20)
			reference[19], reference[20] = reference[20], reference[19]
			refuse(errIncomplete)
			reference[19], reference[20] = reference[20], reference[19]
			conflict := demandRow(20)
			conflict.Message.Conversation = proto.String("changed")
			record("offline", conflict)
			refuse(errEvidence)
		})
	}

	t.Run("cross-source quote", func(t *testing.T) {
		r := reconstruction{inbox, fixtureScope()}
		child, parent := demandRow(1), demandRow(2)
		child.Message = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("reply"), ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("2")}}}
		if err := r.record(ctx, db, "history", child); err != nil {
			t.Fatal(err)
		}
		if err := r.record(ctx, db, "live", parent); err != nil {
			t.Fatal(err)
		}
		if _, err := r.verify(ctx, reader, []*waWeb.WebMessageInfo{parent, child}); err != nil {
			t.Fatal(err)
		}
	})
}
