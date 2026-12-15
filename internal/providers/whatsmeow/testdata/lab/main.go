// Manual secondary-device lab. Never imported by the bridge or run by go test.
package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow/devicestore"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
)

const usage = "usage: lab store-init|store-inbox|store-check|pair-secondary|pair-listen-secondary|check-secondary|listen-secondary|capture-secondary OR lab PRIVATE_SOCKET_DIR check|observe|history|history-delayed|history-offline"

func main() {
	result := run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	fmt.Println(result)
	if result != "verified" && result != "observed" && result != "page-inspected" {
		os.Exit(1)
	}
}

func authorized(mode string, in io.Reader, out io.Writer) bool {
	var confirm string
	switch mode {
	case "capture-secondary":
		confirm = "CAPTURE SECONDARY INBOX"
	case "pair-listen-secondary":
		confirm = "PAIR AND LISTEN SECONDARY"
	case "listen-secondary":
		confirm = "LISTEN SECONDARY INBOX"
	case "pair-secondary":
		confirm = "PAIR SECONDARY"
	case "check":
		return true
	case "observe":
		confirm = "CONNECT SECONDARY"
	case "history-offline":
		confirm = "PREPARE OFFLINE SECONDARY HISTORY"
	case "history-delayed":
		confirm = "REQUEST ONE DELAYED SECONDARY HISTORY PAGE"
	case "history":
		confirm = "REQUEST ONE SECONDARY HISTORY PAGE"
	default:
		return false
	}
	fmt.Fprintf(out, "Secondary account only; no production identity. Type %s to proceed:\n", confirm)
	line, err := bufio.NewReader(io.LimitReader(in, 128)).ReadString('\n')
	return err == nil && strings.TrimSuffix(line, "\n") == confirm
}

func run(ctx context.Context, args []string, in io.Reader, out, console io.Writer) string {
	if len(args) == 1 && (args[0] == "capture-secondary" || args[0] == "pair-listen-secondary" || args[0] == "check-secondary" || args[0] == "listen-secondary") {
		return secondaryInbox(ctx, args[0], out)
	}
	if len(args) == 1 && args[0] == "pair-secondary" {
		return pairSecondary(ctx)
	}
	if len(args) == 1 && (args[0] == "store-inbox" || args[0] == "store-check" || args[0] == "store-init") {
		action := devicestore.Check
		if args[0] == "store-inbox" {
			action = devicestore.PrepareInbox
		}
		if args[0] == "store-init" {
			action = devicestore.Initialize
		}
		if err := action(ctx, os.Getenv("BIFROST_DEVICE_DATABASE_URL")); err != nil {
			return err.Error()
		}
		return "verified"
	}
	if len(args) != 2 {
		return usage
	}
	switch args[1] {
	case "check", "observe", "history", "history-delayed", "history-offline":
	default:
		return usage
	}
	cfg := localConfig(args[0])
	if cfg == nil {
		return "private-socket-required"
	}
	input := bufio.NewReader(in)
	if !authorized(args[1], input, console) {
		return "not-authorized"
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	return withDevice(ctx, db, func(ctx context.Context, dev *store.Device, valid func() bool) string {
		if args[1] == "check" {
			return "verified"
		}
		return listen(ctx, dev, valid, args[1], input, out, console)
	})
}

// Match the existing lab role, database and socket. Never accept a DSN or
// inherit alternate pgx destinations, service files or runtime options.
func localConfig(dir string) *pgx.ConnConfig {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return nil
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || real != dir {
		return nil
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return nil
	}
	sock, err := os.Lstat(filepath.Join(dir, ".s.PGSQL.5432"))
	if err != nil || sock.Mode()&os.ModeSocket == 0 || sock.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return nil
	}
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "PG") {
			return nil
		}
	}
	cfg, err := pgx.ParseConfig("postgres://device@/lifecycle?port=5432&sslmode=disable&host=" + url.QueryEscape(dir))
	if err != nil || cfg.Host != dir || len(cfg.Fallbacks) != 0 {
		return nil
	}
	cfg.RuntimeParams = map[string]string{"search_path": "public", "statement_timeout": "5000"}
	cfg.ConnectTimeout = 5 * time.Second
	return cfg
}

func fingerprint(d *store.Device) []byte {
	fp := devicestore.Fingerprint(d)
	if fp == [32]byte{} {
		return nil
	}
	return fp[:]
}

type session func(context.Context, *store.Device, func() bool) string

func withDevice(ctx context.Context, db *sql.DB, start session) string {
	// Closing a pooled connection alone would not release a session lock.
	db.SetMaxIdleConns(0)
	lease, err := db.Conn(ctx)
	if err != nil {
		return "database-unavailable"
	}
	defer lease.Close()
	var locked bool
	if lease.QueryRowContext(ctx, "SELECT pg_try_advisory_lock(184209873)").Scan(&locked) != nil || !locked {
		return "busy-or-unavailable"
	}
	var version int
	if lease.QueryRowContext(ctx, "SELECT (SELECT version FROM whatsmeow_version)").Scan(&version) != nil || version != 16 {
		return "schema-mismatch"
	}
	s := sqlstore.NewWithDB(db, "postgres", nil)
	devices, err := s.GetAllDevices(ctx)
	if err != nil || len(devices) != 1 {
		return "expected-one-device"
	}
	d := devices[0]
	expected := fingerprint(d)
	if expected == nil {
		return "identity-mismatch"
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	valid := func() bool {
		ping, stop := context.WithTimeout(ctx, 3*time.Second)
		defer stop()
		var saved []byte
		const check = `SELECT fingerprint FROM probe WHERE id AND
 (SELECT count(*) FROM whatsmeow_device)=1 AND EXISTS (SELECT FROM whatsmeow_device WHERE jid=$1)`
		return lease.QueryRowContext(ping, check, d.GetJID().String()).Scan(&saved) == nil && bytes.Equal(saved, expected)
	}
	if !valid() {
		return "identity-mismatch"
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !valid() {
					cancel()
					return
				}
			}
		}
	}()
	result := start(ctx, d, valid)
	cancel()
	<-done
	return result
}
