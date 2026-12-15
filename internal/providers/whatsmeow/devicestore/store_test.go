package devicestore

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestRejectApplicationCredentials(t *testing.T) {
	for _, dsn := range []string{"", "postgres://bifrost:private@localhost/bifrost", "postgres://postgres@localhost/bifrost_device", "postgres://bifrost_device@localhost/openwa"} {
		if err := Initialize(t.Context(), dsn); err != ErrConfig {
			t.Fatal("expected sanitized configuration refusal", err)
		}
	}
}

// No administrator connection string is accepted. The only privileged SQL in
// this test targets a new cluster in a private temporary directory.
func TestIsolatedDeviceStore(t *testing.T) {
	bin := os.Getenv("BIFROST_TEST_PG_BIN")
	if bin == "" {
		t.Skip("set BIFROST_TEST_PG_BIN to the directory containing initdb and pg_ctl")
	}
	ctx := t.Context()
	dir, err := os.MkdirTemp("/tmp", "bf-device-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	data := filepath.Join(dir, "data")
	command := func(program string, args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, filepath.Join(bin, program), args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s failed: %s", program, out)
		}
	}
	command("initdb", "-D", data, "-U", "postgres", "--auth-local=trust", "--auth-host=reject", "--no-locale", "-E", "UTF8")
	command("pg_ctl", "-D", data, "-l", filepath.Join(dir, "log"), "-o", "-c listen_addresses='' -k "+dir, "-w", "start")
	t.Cleanup(func() { command("pg_ctl", "-D", data, "-m", "fast", "-w", "stop") })
	dsn := func(role, db string) string {
		return "postgres://" + role + "@/" + db + "?sslmode=disable&port=5432&host=" + url.QueryEscape(dir)
	}
	connect := func(role, db string) *pgx.Conn {
		t.Helper()
		cfg, err := pgx.ParseConfig(dsn(role, db))
		if err != nil || cfg.Host != dir || len(cfg.Fallbacks) > 0 || cfg.Database != db || cfg.User != role {
			t.Fatal("invalid isolated connection")
		}
		c, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close(context.Background()) })
		return c
	}
	admin := connect("postgres", "postgres")
	run := func(c *pgx.Conn, q string) {
		t.Helper()
		if _, err := c.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	script, err := os.ReadFile("../../../../deploy/whatsmeow/provision.sql")
	if err != nil {
		t.Fatal(err)
	}
	// Provisioning statements are single lines; CREATE DATABASE needs autocommit.
	current := admin
	for _, q := range strings.Split(string(script), "\n") {
		if q == "" || strings.HasPrefix(q, "--") {
			continue
		}
		if q == `\connect bifrost_device` {
			current = connect("postgres", name)
			continue
		}
		run(current, q)
	}
	run(admin, "ALTER ROLE bifrost_device LOGIN")
	run(admin, "CREATE ROLE fixture_bridge LOGIN")
	run(admin, "CREATE DATABASE fixture_bridge OWNER fixture_bridge")
	device := dsn(name, name)
	expect := func(fn func(context.Context, string) error, want error) {
		t.Helper()
		if err := fn(ctx, device); err != want {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
	expect(Initialize, ErrAccess) // PUBLIC can still connect to the bridge database.
	run(admin, "REVOKE ALL ON DATABASE fixture_bridge FROM PUBLIC")
	for _, wrong := range []string{dsn(name, "fixture_bridge"), dsn("fixture_bridge", name)} {
		c, err := pgx.Connect(ctx, wrong)
		if c != nil {
			c.Close(ctx)
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatal("expected CONNECT denial", err)
		}
	}
	expect(Check, ErrSchema)
	expect(Initialize, nil)
	expect(Check, nil)
	expect(CheckInboxSchema, ErrSchema)
	expect(PrepareInbox, nil)
	expect(CheckInboxSchema, nil)
	expect(PrepareInbox, nil)
	expect(Check, nil)
	t.Run("session", func(t *testing.T) { testSession(t, admin, dsn("fixture_bridge", "fixture_bridge"), device) })
	owner := connect(name, name)
	run(owner, `INSERT INTO whatsmeow_lid_map (lid,pn) VALUES ('123','456')`)
	expect(Initialize, nil)
	var n int
	if err := owner.QueryRow(ctx, "SELECT count(*) FROM whatsmeow_lid_map").Scan(&n); err != nil || n != 1 {
		t.Fatal("existing state changed", err)
	}
	run(owner, "SELECT pg_advisory_lock(184209874)")
	expect(Initialize, ErrAccess)
	expect(CheckInboxSchema, ErrAccess)
	run(owner, "SELECT pg_advisory_unlock(184209874)")
	run(admin, "ALTER ROLE bifrost_device CREATEDB")
	expect(Check, ErrAccess)
	run(admin, "ALTER ROLE bifrost_device NOCREATEDB")
	run(owner, "UPDATE whatsmeow_version SET version=15")
	expect(Initialize, ErrSchema)
	expect(Check, ErrSchema)
	run(owner, "UPDATE whatsmeow_version SET version=17")
	expect(Initialize, ErrSchema)
	run(owner, "UPDATE whatsmeow_version SET version=16")
	expect(Check, nil)
	run(owner, "ALTER TABLE bifrost_pending_sync RENAME COLUMN sealed TO broken")
	expect(Check, ErrSchema)
	expect(PrepareInbox, ErrSchema)
	run(owner, "ALTER TABLE bifrost_pending_sync RENAME COLUMN broken TO sealed")
	run(owner, "ALTER TABLE bifrost_inbox RENAME COLUMN sealed TO broken")
	expect(PrepareInbox, ErrSchema)
	expect(Check, ErrSchema)
	run(owner, "ALTER TABLE bifrost_inbox RENAME COLUMN broken TO sealed")
	run(owner, "DROP TABLE bifrost_pending_sync")
	expect(CheckInboxSchema, ErrSchema)
	expect(Check, nil)
	expect(PrepareInbox, nil)
	expect(CheckInboxSchema, nil)
	run(owner, "ALTER TABLE whatsmeow_device DROP COLUMN noise_key")
	expect(Check, ErrSchema)
	expect(Initialize, ErrSchema)
}
