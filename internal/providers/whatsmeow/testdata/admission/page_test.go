// A single RECENT or INITIAL_STATUS_V3 page, not on-demand pagination or production storage.
package whatsmeow

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/jackc/pgx/v5"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/postgres/db"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"google.golang.org/protobuf/proto"
)

const pageLimit = 1 << 20 // fixture bounds only, not a provider limit
const pageDDL = `CREATE TABLE probe_pages (
 job_id bigint PRIMARY KEY REFERENCES jobs(id),
 sealed bytea NOT NULL CHECK (octet_length(sealed) BETWEEN 28 AND 1048604)
)`

// DownloadHistorySync also updates device state (some errors are logged
// rather than returned). Use the SDK's authenticated Download stage only,
// then bound decompression and validate before publishing a bridge page.
func decodeFixturePage(n *waE2E.HistorySyncNotification, compressed []byte) (*waHistorySync.HistorySync, error) {
	hash := sha256.Sum256(compressed)
	if uint64(len(compressed)) != n.GetFileLength() || len(compressed) > pageLimit || !bytes.Equal(hash[:], n.GetFileSHA256()) {
		return nil, errEvidence
	}
	src := bytes.NewReader(compressed)
	reader, err := zlib.NewReader(src)
	if err != nil {
		return nil, errEvidence
	}
	defer reader.Close()
	raw, err := io.ReadAll(io.LimitReader(reader, pageLimit+1))
	if err != nil || len(raw) > pageLimit || src.Len() != 0 {
		return nil, errEvidence
	}
	var page waHistorySync.HistorySync
	if proto.Unmarshal(raw, &page) != nil || n.ChunkOrder == nil ||
		page.ChunkOrder == nil || page.GetChunkOrder() != n.GetChunkOrder() {
		return nil, errEvidence
	}
	if n.GetSyncType() == waE2E.HistorySyncType_INITIAL_STATUS_V3 {
		if page.GetSyncType() != waHistorySync.HistorySync_INITIAL_STATUS_V3 || len(page.Conversations) != 0 || len(page.StatusV3Messages) == 0 {
			return nil, errEvidence
		}
		for _, post := range page.StatusV3Messages {
			if !fixtureStatusPost(post) {
				return nil, errEvidence
			}
		}
		return &page, nil
	}
	if n.GetSyncType() != waE2E.HistorySyncType_RECENT || page.GetSyncType() != waHistorySync.HistorySync_RECENT || len(page.StatusV3Messages) != 0 || len(page.Conversations) == 0 {
		return nil, errEvidence
	}
	for _, chat := range page.Conversations {
		if chat.GetID() == "" || len(chat.GetMessages()) == 0 {
			return nil, errEvidence
		}
		for _, msg := range chat.GetMessages() {
			key := msg.GetMessage().GetKey()
			if key.GetRemoteJID() != chat.GetID() || key.GetID() == "" {
				return nil, errEvidence
			}
		}
	}
	return &page, nil
}

type pageProbe struct {
	client *Client
	inbox  *historyInbox
	bridge *pgx.Conn
}

// Neither store holds a lock across the HTTP request. Revalidate both the
// writer and the original job claim at publish time. No distributed commit:
// this transaction writes only the disposable bridge schema.
func (p pageProbe) withClaim(ctx context.Context, j delivery.Job, fn func(pgx.Tx) error) error {
	return p.inbox.owned(ctx, func(_ context.Context) error {
		return pgx.BeginFunc(ctx, p.bridge, func(tx pgx.Tx) error {
			row, err := db.New(tx).LockClaim(ctx, db.LockClaimParams{ID: j.ID, ClaimToken: j.Token})
			if errors.Is(err, pgx.ErrNoRows) {
				return delivery.ErrClaimLost
			}
			if err != nil {
				return err
			}
			if row.AccountID != "fixture-account" || row.AccountID != j.AccountID ||
				row.Kind != "probe-history" || row.Stream != "fixture-history" ||
				row.Dedup != j.Dedup || !bytes.Equal(row.Payload, j.Payload) {
				return errEvidence
			}
			return fn(tx)
		})
	})
}

func (p pageProbe) recoverPage(ctx context.Context, j delivery.Job, beforeCommit func()) (*waHistorySync.HistorySync, error) {
	var packet historyPacket
	if json.Unmarshal(j.Payload, &packet) != nil {
		return nil, errEvidence
	}
	record, err := p.inbox.open(packet)
	if err != nil || j.Dedup != "history:"+record.Envelope.Info.ID {
		return nil, errEvidence
	}
	n, err := record.notification()
	if err != nil || (n.GetSyncType() != waE2E.HistorySyncType_RECENT && n.GetSyncType() != waE2E.HistorySyncType_INITIAL_STATUS_V3) || n.ChunkOrder == nil ||
		n.InitialHistBootstrapInlinePayload != nil || n.GetFileLength() == 0 || n.GetFileLength() > pageLimit ||
		len(n.MediaKey) != 32 || len(n.FileSHA256) != 32 || len(n.FileEncSHA256) != 32 ||
		bytes.Equal(n.FileSHA256, n.FileEncSHA256) {
		return nil, errEvidence
	}
	aad := append(fmt.Appendf(nil, "fixture-page/%d/%d/", n.GetSyncType(), j.ID), packet.Binding...)
	var sealed []byte
	err = p.withClaim(ctx, j, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT sealed FROM probe_pages WHERE job_id=$1`, j.ID).Scan(&sealed)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if sealed != nil {
		data, err := p.inbox.aead.Open(nil, nil, sealed, aad)
		if err != nil {
			return nil, errEvidence
		}
		return decodeFixturePage(n, data)
	}
	data, err := p.client.Download(ctx, n)
	if err != nil {
		return nil, err
	}
	page, err := decodeFixturePage(n, data)
	if err != nil {
		return nil, err
	}
	sealed = p.inbox.aead.Seal(nil, nil, data, aad)
	err = p.withClaim(ctx, j, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO probe_pages(job_id,sealed) VALUES($1,$2)`, j.ID, sealed); err != nil {
			return err
		}
		if beforeCommit != nil {
			beforeCommit()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return page, nil
}
