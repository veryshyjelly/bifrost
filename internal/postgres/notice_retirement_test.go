package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/veryshyjelly/bifrost/internal/control"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/operations"
)

func TestRetireUncertainNoticesAfterRecovery(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	event := delivery.Event{AccountID: "fixture-account", Kind: "management", Dedup: "management:event", Stream: "management:event", Payload: json.RawMessage(`{"id":"event","type":"session_status","data":{"event":"session.status","status":"ready"}}`)}
	if ok, err := s.Enqueue(ctx, event); err != nil || !ok {
		t.Fatal(ok, err)
	}
	j := claim(t, s)
	plan, err := s.PrepareOperationNotice(ctx, j, operations.Settings{Session: "session", Management: -100, OwnerID: 42, CommandTTL: 60, ControlTTL: 60, NoticeTTL: 60, SyncTimezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	key, request, err := plan.FrozenPacket(0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginEffect(ctx, j, key, request); err != nil {
		t.Fatal(err)
	}
	age := func() {
		t.Helper()
		if _, err := s.pool.Exec(ctx, `UPDATE jobs SET created=now()-interval '20 days',due=now()-interval '168 hours' WHERE id=$1`, j.ID); err != nil {
			t.Fatal(err)
		}
	}
	check := func(account string, want int64) {
		t.Helper()
		call, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if n, err := s.RetireUncertainNotices(call, account); err != nil || n != want {
			t.Fatalf("retired %d, want %d: %v", n, want, err)
		}
	}
	age()
	check(j.AccountID, 0) // Still sending.
	expire(t, s, j)
	if n, err := s.RecoverExpired(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	check(j.AccountID, 0) // A crash starts a new clock even for a very old job.
	age()
	check("another-account", 0)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rollback(tx)
	if _, err = tx.Exec(ctx, "SELECT id FROM jobs WHERE id=$1 FOR UPDATE", j.ID); err != nil {
		t.Fatal(err)
	}
	check(j.AccountID, 0) // A concurrent operator owns this row.
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	check(j.AccountID, 1)
	check(j.AccountID, 0)
	if err := s.Review(ctx, j.ID, true, true); !errors.Is(err, delivery.ErrInvalid) {
		t.Fatal("retired job was reopened", err)
	}
	if ok, err := s.Enqueue(ctx, event); ok || err != nil {
		t.Fatal("duplicate notice admitted", err)
	}
	var intact bool
	err = s.pool.QueryRow(ctx, `SELECT j.state='done' AND NOT p.complete AND e.state='uncertain' AND e.request=$2::jsonb AND e.result IS NULL
 FROM jobs j JOIN effects e ON e.job_id=j.id JOIN control_plans p ON p.job_id=j.id WHERE j.id=$1`, j.ID, request).Scan(&intact)
	if err != nil || !intact {
		t.Fatal("lost uncertain evidence", err)
	}
}

func TestRetireUncertainNoticesScope(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Use real control serialization, including packet-specific report targets.
	add := func(id string, report bool, mutate func(*control.Plan)) {
		t.Helper()
		kind, key, stream := "management", "management:"+id, "management:"+id
		payload := map[string]string{"id": id, "type": "delivery_problem"}
		target := control.Target{BotID: "master", ChatID: -100}
		packet := control.Packet{Text: "notice"}
		if report {
			kind, key, stream = "control-sync-report", "sync-finish:"+id, "metadata-notice:"+id
			payload = map[string]string{"RunID": id, "Session": "fixture", "Source": "cron"}
			packet.Target = &target
		}
		p := control.Plan{Key: key, Target: target, Packets: []control.Packet{packet}, ReplyTTLSeconds: 60}
		if mutate != nil {
			mutate(&p)
		}
		effect, request, err := p.FrozenPacket(0)
		if err != nil {
			t.Fatal(err)
		}
		var job int64
		err = s.pool.QueryRow(ctx, `INSERT INTO jobs(account_id,kind,dedup,stream,payload,state,due)
 VALUES('fixture-account',$1,$2,$3,$4,'uncertain',now()-interval '8 days') RETURNING id`, kind, key, stream, payload).Scan(&job)
		if err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO control_plans(account_id,plan_key,job_id,payload) VALUES('fixture-account',$1,$2,$3)`, key, job, p)
		exec(`INSERT INTO effects(account_id,effect_key,job_id,state,request) VALUES('fixture-account',$1,$2,'uncertain',$3)`, effect, job, request)
		if report {
			exec(`INSERT INTO metadata_runs(account_id,run_id,session_id,scope,source_id,source,state) VALUES('fixture-account',$1,'fixture','all','','cron','completed')`, id)
			exec(`INSERT INTO metadata_reports(account_id,run_id,job_id,payload) VALUES('fixture-account',$1,$2,'{}')`, id, job)
		}
	}
	for _, id := range []string{"eligible", "operator", "relay", "partial", "retry", "blocked", "mismatch", "failed"} {
		add(id, false, nil)
	}
	add("interactive", false, func(p *control.Plan) { p.Packets[0].RemoveKeyboard = true })
	add("multi", false, func(p *control.Plan) { p.Packets = append(p.Packets, p.Packets[0]) })
	add("sync", true, nil)
	add("running", true, nil)
	exec(`UPDATE jobs SET payload=jsonb_set(payload,'{type}','"operator_action"') WHERE dedup='management:operator';
 UPDATE jobs SET kind='tg' WHERE dedup='management:relay';
 UPDATE jobs SET state='failed' WHERE dedup='management:failed';
 UPDATE effects SET request=jsonb_set(request,'{Packet,Text}','"different"') WHERE effect_key='management:mismatch:text:0';
 INSERT INTO effects(account_id,effect_key,job_id,state,request,result) SELECT account_id,'other',id,'done','{}','{}' FROM jobs WHERE dedup='management:partial';
 UPDATE metadata_runs SET state='running' WHERE run_id='running';`)
	enqueue(t, s, "later", "management:blocked")
	var retry int64
	if err := s.pool.QueryRow(ctx, `SELECT id FROM jobs WHERE dedup='management:retry'`).Scan(&retry); err != nil {
		t.Fatal(err)
	}
	if err := s.Review(ctx, retry, true, true); err != nil {
		t.Fatal(err)
	}
	if n, err := s.RetireUncertainNotices(ctx, "fixture-account"); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	var done string
	if err := s.pool.QueryRow(ctx, `SELECT string_agg(dedup,',' ORDER BY dedup) FROM jobs WHERE state='done'`).Scan(&done); err != nil || done != "management:eligible,sync-finish:sync" {
		t.Fatal(done, err)
	}
	if got := claim(t, s); got.ID != retry {
		t.Fatal("operator retry lost")
	}
}
