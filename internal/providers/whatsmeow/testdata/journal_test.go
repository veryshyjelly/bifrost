package whatsmeow

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

const frozen = `{"id":"fixture-message","destination":"123","text":"fixture"}`

// A separate schema per fault, shared only with that fault's child process.
func probeSchema(t *testing.T) (string, *pgx.Conn) {
	t.Helper()
	ctx := t.Context()
	base := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("requires a disposable PostgreSQL instance")
	}
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal("invalid test database configuration")
	}
	schema := "wm_probe_" + strings.ToLower(rand.Text())
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	conn, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal("test database unavailable")
	}
	name := pgx.Identifier{schema}.Sanitize()
	if _, err = conn.Exec(ctx, "CREATE SCHEMA "+name); err != nil {
		conn.Close(ctx)
		t.Fatal(err)
	}
	t.Cleanup(func() {
		clean, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		defer conn.Close(clean)
		if _, err := conn.Exec(clean, "DROP SCHEMA "+name+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	return u.String(), conn
}

func bridgeJournal(t *testing.T) (string, *pgx.Conn) {
	t.Helper()
	ctx := t.Context()
	dsn, conn := probeSchema(t)
	s, err := postgres.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InitializeIdentity(ctx, "fixture-account", [32]byte{}); err != nil {
		t.Fatal(err)
	}
	return dsn, conn
}

func journal(t *testing.T) (string, *pgx.Conn) {
	t.Helper()
	ctx := t.Context()
	dsn, conn := bridgeJournal(t)
	s := openJournal(t, dsn)
	for _, key := range []string{"first", "later"} {
		event := delivery.Event{AccountID: "fixture-account", Dedup: key, Kind: "probe", Stream: "fixture", Payload: json.RawMessage(frozen)}
		if ok, err := s.Enqueue(ctx, event); err != nil || !ok {
			t.Fatal("enqueue", err)
		}
	}
	return dsn, conn
}

func openJournal(t *testing.T, dsn string) *postgres.Store {
	s, err := postgres.Open(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// These exits intentionally bypass all worker and client cleanup. The child
// cannot reach the network except for the isolated DB and loopback socket.
const crashExit = 71

func runWorker(t *testing.T, s *postgres.Store, g *generation, fault string) <-chan delivery.State {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	t.Cleanup(cancel)
	result := make(chan delivery.State, 1)
	handler := func(ctx context.Context, j delivery.Job, e *delivery.Effects) error {
		return g.run(ctx, func() error {
			_, err := e.Do("send:"+j.Dedup, j.Payload, func(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
				var req struct{ ID, Destination, Text string }
				if json.Unmarshal(raw, &req) != nil {
					return nil, delivery.ErrInvalid
				}
				resp, err := g.write(ctx, types.NewJID(req.Destination, types.NewsletterServer), &waE2E.Message{Conversation: &req.Text}, req.ID)
				if err != nil {
					return nil, err
				}
				if fault == "after_ack" {
					os.Exit(crashExit)
				}
				return json.Marshal(map[string]any{"id": resp.ID, "timestamp": resp.Timestamp.Unix()})
			})
			if err == nil && fault == "after_receipt" {
				os.Exit(crashExit)
			}
			return err
		})
	}
	var state delivery.State
	w, err := delivery.NewWorker(s, map[string]delivery.Handler{"probe": handler}, delivery.WorkerOptions{Report: func(r delivery.Report) { state = r.State; cancel() }})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		if err := w.Run(ctx); err != nil {
			t.Error(err)
		}
		result <- state
	}()
	return result
}

func TestWriteCrashChild(t *testing.T) {
	fault := os.Getenv("BIFROST_PROBE_CRASH")
	switch fault {
	case "after_write", "after_ack", "after_receipt":
	default:
		return
	}
	s := openJournal(t, os.Getenv("BIFROST_PROBE_DSN"))
	_, g, peer := start(t)
	done := runWorker(t, s, g, fault)
	readFrame(t, peer)
	if fault == "after_write" {
		os.Exit(crashExit)
	}
	if !ack(t, g.client, "") {
		t.Fatal("missing ACK waiter")
	}
	t.Fatalf("failed to crash before job completion: %s", <-done)
}

func crashProbe(t *testing.T, child, dsn, fault string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+child+"$")
	cmd.Env = append(os.Environ(), "BIFROST_PROBE_CRASH="+fault, "BIFROST_PROBE_DSN="+dsn)
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != crashExit {
		t.Fatalf("unexpected child result: %v", err)
	}
}

func assertJournal(t *testing.T, conn *pgx.Conn, job, effect string) {
	t.Helper()
	// Normal failure stores JSON null, while lease recovery preserves SQL NULL.
	var ok bool
	err := conn.QueryRow(t.Context(), `SELECT j.state=$1 AND e.state=$2 AND e.request=$3::jsonb AND
  CASE WHEN e.state='done' THEN e.result='{"id":"fixture-message","timestamp":1700000000}'::jsonb
       ELSE e.result IS NULL OR e.result='null'::jsonb END
  AND (SELECT count(*) FROM effects)=1 AND (SELECT state='pending' AND attempts=0 FROM jobs WHERE dedup='later')
  FROM jobs j JOIN effects e ON j.id=e.job_id WHERE j.dedup='first' AND e.effect_key='send:first'`, job, effect, frozen).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("expected %s/%s, original packet and untouched successor: %v", job, effect, err)
	}
}

func TestDurableWriteBoundary(t *testing.T) {
	for _, fault := range []string{"disconnect", "after_write", "after_ack", "after_receipt"} {
		t.Run(fault, func(t *testing.T) {
			dsn, conn := journal(t)
			ctx := t.Context()
			if fault != "disconnect" {
				crashProbe(t, "TestWriteCrashChild", dsn, fault)
				before := "sending"
				if fault == "after_receipt" {
					before = "done"
				}
				assertJournal(t, conn, "running", before)
				if _, err := conn.Exec(ctx, `UPDATE jobs SET lease_until=clock_timestamp()-interval '1 second' WHERE dedup='first'`); err != nil {
					t.Fatal(err)
				}
			}
			s := openJournal(t, dsn)
			owner, g, p := start(t)
			if fault == "disconnect" {
				done := runWorker(t, s, g, "")
				readFrame(t, p)
				drop(t, g.client, p)
				g, p = rotate(t, owner, g)
				if state := <-done; state != delivery.Uncertain {
					t.Fatal(state)
				}
			} else if n, err := s.RecoverExpired(ctx); err != nil || n != 1 {
				t.Fatal("recovery", n, err)
			}
			next := observe(t, p)
			if fault == "after_receipt" {
				assertJournal(t, conn, "pending", "done")
				if state := <-runWorker(t, s, g, ""); state != delivery.Done {
					t.Fatal(state)
				}
				assertJournal(t, conn, "done", "done")
			} else {
				assertJournal(t, conn, "uncertain", "uncertain")
				if _, err := s.Claim(ctx, time.Minute); !errors.Is(err, delivery.ErrNoJob) {
					t.Fatal("unresolved write replayed or overtaken", err)
				}
			}
			requireQuiet(t, g.client, next)
		})
	}
}
