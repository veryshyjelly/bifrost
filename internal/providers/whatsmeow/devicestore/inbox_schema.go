package devicestore

import (
	"context"
	"database/sql"
	"time"
)

const inboxDDL = `CREATE TABLE bifrost_inbox (
 seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 hash bytea NOT NULL UNIQUE CHECK(octet_length(hash)=32),
 binding bytea NOT NULL CHECK(octet_length(binding)=32),
 sealed bytea CHECK(octet_length(sealed) BETWEEN 28 AND 1048576)
)`

// CheckInboxSchema requires both inbox tables without provisioning either.
func CheckInboxSchema(ctx context.Context, dsn string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	db, err := openLocked(ctx, dsn, true)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := verify(ctx, db); err != nil {
		return err
	}
	var ready bool
	if db.QueryRowContext(ctx, `SELECT to_regclass('bifrost_inbox') IS NOT NULL AND to_regclass('bifrost_pending_sync') IS NOT NULL`).Scan(&ready) != nil || !ready {
		return ErrSchema
	}
	return nil
}

// PrepareInbox is an explicit, additive operation on a previously verified
// device schema. Passive checks and session startup cannot provision it.
func PrepareInbox(ctx context.Context, dsn string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	db, err := openLocked(ctx, dsn, false)
	if err != nil {
		return err
	}
	defer db.Close()
	if err = verify(ctx, db); err != nil {
		return err
	}
	var exists bool
	if db.QueryRowContext(ctx, `SELECT to_regclass('bifrost_inbox') IS NOT NULL`).Scan(&exists) != nil {
		return ErrSchema
	}
	var staged bool
	if db.QueryRowContext(ctx, `SELECT to_regclass('bifrost_pending_sync') IS NOT NULL`).Scan(&staged) != nil {
		return ErrSchema
	}
	if exists && staged {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return ErrInit
	}
	defer tx.Rollback()
	if !exists {
		if _, err = tx.ExecContext(ctx, inboxDDL); err != nil {
			return ErrInit
		}
	}
	if _, err = tx.ExecContext(ctx, `CREATE TABLE bifrost_pending_sync (
 hash bytea PRIMARY KEY REFERENCES bifrost_inbox(hash),
 sealed bytea NOT NULL CHECK (octet_length(sealed) BETWEEN 28 AND 1048576)
 )`); err != nil || verifyPendingSync(ctx, tx) != nil {
		return ErrInit
	}
	if verifyInbox(ctx, tx) != nil || tx.Commit() != nil {
		return ErrInit
	}
	return nil
}

type rowReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func verifyInbox(ctx context.Context, db rowReader) error {
	var ok bool
	if db.QueryRowContext(ctx, `SELECT c.relowner=current_user::regrole AND c.relkind='r' AND c.relpersistence='p'
 AND (SELECT string_agg(concat_ws(':',a.attname,a.atttypid::regtype::text,a.attnotnull,a.attidentity),',' ORDER BY a.attnum)
 FROM pg_attribute a WHERE a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped)='seq:bigint:t:a,hash:bytea:t:,binding:bytea:t:,sealed:bytea:f:'
 AND (SELECT count(*)=5 AND bool_and(convalidated) AND count(*) FILTER(WHERE contype='c')=3
 AND bool_or(contype='p' AND conkey=ARRAY[1]::smallint[]) AND bool_or(contype='u' AND conkey=ARRAY[2]::smallint[])
 FROM pg_constraint WHERE conrelid=c.oid AND contype<>'n')
 FROM pg_class c WHERE c.oid=to_regclass('bifrost_inbox')`).Scan(&ok) != nil || !ok {
		return ErrSchema
	}
	return nil
}

func verifyPendingSync(ctx context.Context, db rowReader) error {
	var ok bool
	if db.QueryRowContext(ctx, `SELECT c.relowner=current_user::regrole AND c.relkind='r' AND c.relpersistence='p'
 AND (SELECT string_agg(a.attname||':'||a.atttypid::regtype::text,',' ORDER BY a.attnum)='hash:bytea,sealed:bytea' AND bool_and(a.attnotnull)
 FROM pg_attribute a WHERE a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped)
 AND (SELECT count(*)=3 AND bool_and(convalidated) AND bool_or(contype='p' AND conkey=ARRAY[1]::smallint[])
 AND bool_or(contype='f' AND conkey=ARRAY[1]::smallint[] AND confrelid='bifrost_inbox'::regclass AND confkey=ARRAY[2]::smallint[] AND confdeltype='a')
 AND bool_or(contype='c' AND conkey=ARRAY[2]::smallint[]) FROM pg_constraint WHERE conrelid=c.oid AND contype<>'n')
 FROM pg_class c WHERE c.oid=to_regclass('bifrost_pending_sync')`).Scan(&ok) != nil || !ok {
		return ErrSchema
	}
	return nil
}
