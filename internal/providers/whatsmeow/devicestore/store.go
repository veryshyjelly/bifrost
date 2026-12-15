// Package devicestore prepares the isolated native PostgreSQL store. It never
// connects to WhatsApp, opens bridge journals or provisions a login.
package devicestore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/store/sqlstore/upgrades"
)

const name = "bifrost_device"
const schemaVersion = 16

// Reviewed fresh PostgreSQL table, column, type and nullability layout.
const layout = "28152c974d71288069cd455b5a4a198bdfe18f955332f51c8cd26998e800b64e"

var (
	ErrConfig = errors.New("dedicated device database and login required")
	ErrAccess = errors.New("device connection, isolation or ownership check failed")
	ErrSchema = errors.New("device schema missing or incompatible")
	ErrInit   = errors.New("device initialization failed; inspect the isolated store before retrying")
)

// Check is passive. It never invokes the SDK upgrader.
func Check(ctx context.Context, dsn string) error { return prepare(ctx, dsn, false) }

// Initialize only bootstraps an empty store; existing stores are check-only.
func Initialize(ctx context.Context, dsn string) error { return prepare(ctx, dsn, true) }

func prepare(ctx context.Context, dsn string, initialize bool) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	db, err := openLocked(ctx, dsn, !initialize)
	if err != nil {
		return err
	}
	defer db.Close()
	var empty bool
	if db.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT FROM pg_class WHERE relnamespace=current_schema()::regnamespace)`).Scan(&empty) != nil {
		return ErrSchema
	}
	if empty && initialize {
		if sqlstore.NewWithDB(db, "postgres", nil).Upgrade(ctx) != nil {
			return ErrInit
		}
	}
	return verify(ctx, db)
}

// Exclude shared application logins, implicit PUBLIC access, inherited roles
// and accidental grants to other application databases on the same cluster.
const isolation = `SELECT current_database()='bifrost_device' AND current_user='bifrost_device'
 AND session_user=current_user AND current_schema()='bifrost_device'
 AND NOT (rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication OR rolbypassrls)
 AND NOT EXISTS (SELECT FROM pg_auth_members WHERE member=r.oid OR roleid=r.oid)
 AND NOT EXISTS (SELECT FROM pg_namespace WHERE left(nspname,3)<>'pg_' AND nspname NOT IN ('information_schema','public',current_schema()))
 AND NOT EXISTS (SELECT FROM pg_class WHERE relnamespace='public'::regnamespace)
 AND NOT has_schema_privilege('public','CREATE')
 AND NOT has_database_privilege(current_database(),'CREATE,TEMP')
 AND NOT EXISTS (SELECT FROM pg_database d WHERE datallowconn AND NOT datistemplate
     AND datname NOT IN (current_database(),'postgres') AND has_database_privilege(d.oid,'CONNECT'))
 AND NOT EXISTS (SELECT FROM pg_database d, LATERAL aclexplode(coalesce(d.datacl,acldefault('d',d.datdba))) a
     WHERE datname=current_database() AND a.grantee NOT IN (d.datdba,r.oid))
 AND EXISTS (SELECT FROM pg_namespace n WHERE n.nspname=current_schema() AND n.nspowner=r.oid)
 AND NOT EXISTS (SELECT FROM pg_namespace n, LATERAL aclexplode(n.nspacl) a
     WHERE n.nspname=current_schema() AND a.grantee<>r.oid)
 FROM pg_roles r WHERE rolname=current_user`

func signature(ctx context.Context, db *sql.DB) (string, error) {
	var description string
	err := db.QueryRowContext(ctx, `SELECT string_agg(concat_ws(':',c.relname,a.attname,a.atttypid::regtype::text,a.attnotnull),',' ORDER BY c.relname COLLATE "C",a.attnum)
 FROM pg_class c JOIN pg_attribute a ON a.attrelid=c.oid
 WHERE c.relnamespace=current_schema()::regnamespace AND c.relname NOT IN ('bifrost_inbox','bifrost_pending_sync') AND a.attnum>0 AND NOT a.attisdropped AND c.relkind='r' AND c.relowner=current_user::regrole`).Scan(&description)
	if err != nil {
		return "", ErrSchema
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(description))), nil
}

func verify(ctx context.Context, db *sql.DB) error {
	sig, err := signature(ctx, db)
	if err != nil || sig != layout {
		return ErrSchema
	}
	var ok bool
	if db.QueryRowContext(ctx, `SELECT to_regclass('bifrost_inbox') IS NOT NULL`).Scan(&ok) != nil || (ok && verifyInbox(ctx, db) != nil) {
		return ErrSchema
	}
	if db.QueryRowContext(ctx, `SELECT to_regclass('bifrost_pending_sync') IS NOT NULL`).Scan(&ok) != nil || (ok && verifyPendingSync(ctx, db) != nil) {
		return ErrSchema
	}
	if db.QueryRowContext(ctx, `SELECT count(*)=1 AND bool_and(version=$1 AND compat=8) FROM whatsmeow_version`, schemaVersion).Scan(&ok) != nil || !ok {
		return ErrSchema
	}
	return nil
}

func openLocked(ctx context.Context, dsn string, readOnly bool) (*sql.DB, error) {
	if dsn == "" {
		return nil, ErrConfig
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Database != name || cfg.User != name || len(cfg.Fallbacks) > 0 {
		return nil, ErrConfig
	}
	cfg.RuntimeParams = map[string]string{"search_path": name, "application_name": "bifrost-device-setup"}
	if readOnly {
		cfg.RuntimeParams["default_transaction_read_only"] = "on"
	}
	cfg.ConnectTimeout = 5 * time.Second
	var connected atomic.Bool
	db := stdlib.OpenDB(*cfg, stdlib.OptionAfterConnect(func(ctx context.Context, c *pgx.Conn) error {
		// Never let database/sql replace a lost lock session.
		if !connected.CompareAndSwap(false, true) {
			return ErrAccess
		}
		var ok bool
		if err := c.QueryRow(ctx, isolation).Scan(&ok); err != nil || !ok {
			return ErrAccess
		}
		if err := c.QueryRow(ctx, `SELECT pg_try_advisory_lock(184209874)`).Scan(&ok); err != nil || !ok {
			return ErrAccess
		}
		return nil
	}))
	db.SetMaxOpenConns(1)
	if db.PingContext(ctx) != nil {
		db.Close()
		return nil, ErrAccess
	}
	if len(upgrades.Table) != schemaVersion {
		db.Close()
		return nil, ErrSchema
	}
	return db, nil
}
