package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/config"
	"github.com/veryshyjelly/bifrost/internal/history"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	wm "github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	"github.com/veryshyjelly/bifrost/internal/statuses"
)

func TestRuntimeLifecycleBuffersIngressRechecksOnRestartAndStopsOnLostOwnership(t *testing.T) {
	testRuntimeLifecycle(t, false)
}

type fixtureNative struct{ *wm.Generation }

func (fixtureNative) Session(_ context.Context, session string) (*sdk.SessionResponse, error) {
	phone := "12025550999"
	return &sdk.SessionResponse{ID: session, Phone: &phone, Status: "ready", EngineLoaded: true}, nil
}
func (fixtureNative) History(context.Context, history.Request) ([]sdk.ChatHistoryMessage, error) {
	return nil, errors.New("unexpected history")
}
func (fixtureNative) ListStatuses(_ context.Context, r statuses.RefreshRequest) (statuses.Listing, error) {
	// An empty list is a successful refresh; nil is a malformed provider response.
	return statuses.Listing{Request: r, Complete: true, Posts: []statuses.Post{}}, nil
}

func TestRuntimeLifecycleNativeWithoutGateway(t *testing.T) { testRuntimeLifecycle(t, true) }

func testRuntimeLifecycle(t *testing.T, native bool) {
	t.Helper()
	account := "lifecycle-" + t.Name()
	var key [32]byte
	if native {
		key[0] = 1
	}
	store, view := runtimeTestStoreWithKey(t, account, key)
	if _, err := view.Exec(t.Context(), "INSERT INTO bridge_routes(account_id,whatsapp_chat,telegram_chat_id,thread_id) VALUES($1,'12345@g.us',-100,44)", account); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	callback := "http://" + listener.Addr().String()
	const telegramCallback = "http://bifrost.test.svc.cluster.local:3210"
	var probes, sends, packets, logouts, checks, hookWrites, sourceID atomic.Int32
	var webhookToken atomic.Value
	verified := make(chan struct{})
	release := make(chan struct{})
	var unblock sync.Once
	defer unblock.Do(func() { close(release) })
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
			}
			if r.MultipartForm != nil {
				defer r.MultipartForm.RemoveAll()
			}
		}
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		switch method {
		case "logout":
			logouts.Add(1)
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		case "getMe":
			if checks.Add(1) == 1 {
				close(verified)
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":999,"is_bot":true,"username":"fixture_master","first_name":"Fixture"}}`))
		case "setWebhook":
			webhookToken.Store(r.FormValue("secret_token"))
			want := callback
			if hookWrites.Load() > 0 {
				want = telegramCallback
			}
			if r.FormValue("url") != want+"/webhooks/telegram/master" || r.FormValue("drop_pending_updates") == "true" || r.FormValue("secret_token") == "" {
				t.Error("wrong Telegram callback during setup or restart")
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		case "setMyCommands", "setChatMenuButton":
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		case "fixture-session":
			if probes.Add(1) == 1 {
				_, _ = w.Write([]byte(`{"id":"fixture-session","status":"disconnected"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"fixture-session","status":"ready","phone":"12025550999"}`))
		case "status":
			_, _ = w.Write([]byte(`{"statuses":[]}`))
		case "webhooks":
			if r.Method == "GET" {
				_, _ = w.Write([]byte(`[]`))
				return
			}
			hookWrites.Add(1)
			var request struct{ Events []string }
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "hook", "sessionId": "fixture-session", "url": callback + "/webhooks/openwa", "active": true, "events": request.Events})
		case "12345@g.us":
			_, _ = w.Write([]byte(`{"id":"12345@g.us","name":"Fixture group","participants":[]}`))
		case "createForumTopic":
			name := r.FormValue("name")
			thread := 44
			if strings.Contains(name, "Status") {
				thread = 45
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_thread_id": thread, "name": name}})
		case "sendMessage":
			id := 1000 + packets.Add(1)
			if strings.Contains(r.FormValue("text"), "Buffered incoming message") {
				sourceID.Store(id)
				sends.Add(1)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": id, "message_thread_id": 44, "date": time.Now().Unix(), "chat": map[string]any{"id": -100, "type": "supergroup"}, "from": map[string]any{"id": 999, "is_bot": true}, "text": "Delivered"}})
		default:
			t.Errorf("unexpected runtime provider method %s", method)
			http.Error(w, "unsupported", 500)
		}
	}))
	defer func() { unblock.Do(func() { close(release) }); provider.Close() }()
	c := config.Runtime{Config: config.Config{AccountID: account, AdminToken: strings.Repeat("a", 32), OpenWASession: "fixture-session", WebhookSecret: strings.Repeat("s", 32), OwnerID: 123, ManagementChatID: -100, MasterBotID: 999, CommandTTL: time.Minute, ControlTTL: 10 * time.Minute, SyncCron: "off", SyncTimezone: "UTC"}, OpenWAURL: provider.URL, OpenWAKey: "fixture", TelegramURL: provider.URL, CloudURL: provider.URL, MasterToken: "999:fixture-token", Callback: callback, MediaRoot: t.TempDir(), TelegramRoot: t.TempDir(), MaxBytes: 100 << 20, HistoryLimit: 20, DeliveryInterval: 100 * time.Millisecond}
	var roundTrip *nativeRoundTrip
	if native {
		env := map[string]string{
			"DATABASE_URL": "postgres://fixture@localhost/bifrost", "BRIDGE_ADMIN_TOKEN": c.AdminToken, "BRIDGE_ENCRYPTION_KEY": hex.EncodeToString(key[:]),
			"BIFROST_ACCOUNT_ID": account, "BIFROST_SESSION_ID": "fixture-session", "BIFROST_DEVICE_DATABASE_URL": "postgres://bifrost_device@localhost/bifrost_device", "BIFROST_EXPECTED_PHONE": "12025550999",
			"TELEGRAM_OWNER_ID": "123", "TELEGRAM_MANAGEMENT_CHAT_ID": "-100", "TELEGRAM_MASTER_TOKEN": c.MasterToken,
			"TELEGRAM_API_URL": provider.URL, "TELEGRAM_CLOUD_URL": provider.URL, "BRIDGE_CALLBACK_URL": callback,
			"BRIDGE_MEDIA": c.MediaRoot, "TELEGRAM_DATA_ROOT": c.TelegramRoot, "SYNC_CRON": "off", "DELIVERY_INTERVAL_MS": "100",
		}
		settings, err := config.LoadNativeRuntime(func(k string) string { return env[k] })
		if err != nil {
			t.Fatal(err)
		}
		c = settings.Runtime
		roundTrip = newNativeRoundTrip(t, store, c, nil)
	}
	start := func(l net.Listener) (context.CancelFunc, <-chan error) {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			defer close(done)
			if native {
				f := fixtureNative{roundTrip.generation}
				done <- serveOwnedRuntime(ctx, store, c, l, nil, nil, &nativeRuntime{f, f, f}, newPacedRuntime(store, c))
				return
			}
			done <- serveRuntime(ctx, store, c, l, nil)
		}()
		t.Cleanup(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(15 * time.Second):
				t.Error("runtime did not stop")
			}
		})
		return cancel, done
	}
	cancel, done := start(listener)
	select {
	case <-verified:
	case <-time.After(20 * time.Second):
		t.Fatal("runtime never verified local bot")
	}
	if !native && probes.Load() < 2 {
		t.Fatal("bot setup started without waiting for WhatsApp")
	}
	response, err := http.Get(callback + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 503 {
		t.Fatal("runtime ready before verification")
	}
	body := `{"sessionId":"fixture-session","event":"message.received","idempotencyKey":"lifecycle-source","data":{"id":"source","chatId":"12345@g.us","author":"888888@lid","isGroup":true,"chatName":"Fixture group","body":"Buffered incoming message","type":"text","timestamp":1700000000}}`
	post := func(signed bool) int {
		t.Helper()
		req, err := http.NewRequest("POST", callback+"/webhooks/openwa", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if signed {
			mac := hmac.New(sha256.New, []byte(c.WebhookSecret))
			_, _ = mac.Write([]byte(body))
			req.Header.Set("X-OpenWA-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		}
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		return response.StatusCode
	}
	if native {
		roundTrip.incoming(t)
		if post(true) != 404 {
			t.Fatal("gateway callback exposed")
		}
	} else if post(false) != 401 || post(true) != 200 || sends.Load() != 0 {
		t.Fatal("startup ingress authentication/buffering failed")
	}
	unblock.Do(func() { close(release) })
	waitRuntime := func(check func() bool) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			if check() {
				return
			}
			select {
			case err := <-done:
				t.Fatal("runtime stopped before test condition", err)
			default:
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("runtime condition did not complete")
	}
	waitRuntime(func() bool { return sends.Load() == 1 })
	ready := func() bool {
		r, e := http.Get(callback + "/readyz")
		if e != nil {
			return false
		}
		r.Body.Close()
		return r.StatusCode == 200
	}
	waitRuntime(ready)
	pause := func() {
		t.Helper()
		req, err := http.NewRequest("POST", callback+"/v1/release/pause", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+c.AdminToken)
		paused, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		paused.Body.Close()
		if paused.StatusCode != 204 {
			t.Fatal("did not pause", paused.StatusCode)
		}
	}
	if native {
		for generation, replay := range []bool{false, true} {
			if replay {
				if err := roundTrip.lease.Close(t.Context()); err != nil {
					t.Fatal(err)
				}
				roundTrip = newNativeRoundTrip(t, store, c, roundTrip)
				roundTrip.incoming(t)
				listener, err = net.Listen("tcp", strings.TrimPrefix(callback, "http://"))
				if err != nil {
					t.Fatal(err)
				}
				cancel, done = start(listener)
				waitRuntime(ready)
			}
			roundTrip.reply(t, callback, webhookToken.Load().(string), int64(sourceID.Load()), replay, waitRuntime)
			// Readiness precedes the asynchronous Status refresh. Exercise it on
			// both starts instead of racing the worker with the release pause.
			waitRuntime(func() bool {
				var refreshed int
				if err := view.QueryRow(t.Context(), `SELECT count(*) FROM jobs WHERE account_id=$1 AND kind='status-startup' AND state='done'`, account).Scan(&refreshed); err != nil {
					t.Fatal(err)
				}
				return refreshed == generation+1
			})
			pause()
			var receipts, completed, total int
			if err := view.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM native_read_receipts WHERE account_id=$1 AND whatsapp_chat='12345@g.us' AND stanza_id='native-source'), count(*) FILTER(WHERE state='done'),count(*) FROM jobs WHERE account_id=$1 AND kind IN ('wa','tg','management')`, account).Scan(&receipts, &completed, &total); err != nil || receipts != 1 || completed != 3 || total != 3 || sends.Load() != 1 {
				t.Fatalf("native delivery: replay=%t receipts=%d completed=%d total=%d sends=%d err=%v", replay, receipts, completed, total, sends.Load(), err)
			}
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(15 * time.Second):
				t.Fatal("native shutdown blocked")
			}
			if replay && (roundTrip.sends.Load() != 0 || roundTrip.reads.Load() != 0) {
				t.Fatal("replayed confirmed WhatsApp effects")
			}
		}
		if probes.Load() != 0 || hookWrites.Load() != 0 || checks.Load() < 2 || logouts.Load() != 1 {
			t.Fatal("provider isolation failed")
		}
		return
	}
	if post(true) != 200 {
		t.Fatal("duplicate ingress refused")
	}
	pause()
	body = strings.ReplaceAll(body, "source", "during-pause")
	if post(true) != 200 || post(true) != 200 {
		t.Fatal("paused ingress refused")
	}
	var queued int
	if err = view.QueryRow(t.Context(), `SELECT count(*) FROM jobs WHERE kind='wa' AND state='pending' AND attempts=0`).Scan(&queued); err != nil || queued != 1 {
		t.Fatal("missing buffered ingress", queued, err)
	}
	var ciphertext string
	if err = view.QueryRow(t.Context(), "SELECT ciphertext FROM telegram_credentials WHERE bot_id='master'").Scan(&ciphertext); err != nil {
		t.Fatal(err)
	}
	second, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err = serveRuntime(t.Context(), store, c, second, nil); !errors.Is(err, postgres.ErrRuntimeHeld) {
		t.Fatal("second runtime was not refused", err)
	}
	second.Close()
	cancel()
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("runtime shutdown blocked")
	}
	// Cleanup can inspect a completed result without draining the only value.
	listener, err = net.Listen("tcp", strings.TrimPrefix(callback, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	// An older settings job cannot be overtaken. A callback-only refresh must
	// not create a dependency on it or require redoing migration.
	if _, err = view.Exec(t.Context(), `INSERT INTO jobs(account_id,dedup,stream,kind,payload,due)
 VALUES($1,'pending-menu','bot-settings:master','control-menu','{"bot":"master"}',now()+interval '1 day')`, account); err != nil {
		t.Fatal(err)
	}
	c.TelegramCallback = telegramCallback
	_, restarted := start(listener)
	done = restarted
	waitRuntime(func() bool {
		var completed int
		err := view.QueryRow(t.Context(), `SELECT count(*) FROM jobs WHERE kind='wa' AND state='done'`).Scan(&completed)
		return err == nil && completed == 2 && hookWrites.Load() == 2
	})
	if logouts.Load() != 1 || checks.Load() < 3 {
		t.Fatal("restart replayed logout or skipped native verification")
	}
	var setups int
	if err = view.QueryRow(t.Context(), `SELECT count(*) FROM jobs WHERE kind='control-bot-setup'`).Scan(&setups); err != nil || setups != 1 {
		t.Fatal("callback change queued setup behind pending menu", setups, err)
	}
	var after string
	if err = view.QueryRow(t.Context(), "SELECT ciphertext FROM telegram_credentials WHERE bot_id='master'").Scan(&after); err != nil || after != ciphertext {
		t.Fatal("restart replaced original credential", err)
	}
	var copies int
	if err = view.QueryRow(t.Context(), "SELECT count(DISTINCT whatsapp_message_id) FROM message_mappings WHERE whatsapp_message_id IN ('source','during-pause')").Scan(&copies); err != nil || copies != 2 || sends.Load() != 2 {
		t.Fatal("restart replayed message", err)
	}
	if _, err = view.Exec(t.Context(), `SELECT pg_terminate_backend(pid) FROM pg_locks WHERE locktype='advisory' AND granted AND classid=(hashtext('bifrost-runtime')::bigint & 4294967295)::oid AND objid=(hashtext($1)::bigint & 4294967295)::oid`, account); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-restarted:
		if !errors.Is(err, postgres.ErrRuntimeLeaseLost) {
			t.Fatal("lost ownership did not stop runtime", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runtime retained lost ownership")
	}
}
