// The candidate is intentionally test-only. Nothing here starts a worker,
// registers a callback or reads production configuration.
package whatsmeow_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/socket"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
)

// Use a fresh search path for every test, including all connections opened
// after a restart. No public schema fallback and no implicit store upgrade.
func isolatedStore(t *testing.T) func() *sqlstore.Container {
	t.Helper()
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test database configuration")
	}
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { db.Close() })
	schema := "wm_test_" + strings.ToLower(rand.Text())
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err = db.ExecContext(t.Context(), "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal("cannot create test schema")
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := db.ExecContext(ctx, "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Error("cannot drop test schema")
		}
	})
	scoped := cfg.Copy()
	scoped.RuntimeParams["search_path"] = schema
	return func() *sqlstore.Container {
		container := sqlstore.NewWithDB(stdlib.OpenDB(*scoped), "postgres", nil)
		t.Cleanup(func() { container.Close() })
		return container
	}
}

func TestDeviceRestartAfterInterruptedHandshake(t *testing.T) {
	open := isolatedStore(t)
	first := open()
	ctx := t.Context()
	if err := first.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	device := first.NewDevice()
	interruptHandshake(t, device)
	if devices, err := first.GetAllDevices(ctx); err != nil || len(devices) != 0 {
		t.Fatal("failed login left device state")
	}

	// Synthetic, structurally valid storage only. No claim of valid signatures,
	// a completed pairing or a successful login to WhatsApp.
	jid := types.NewADJID("12025550123", 0, 1)
	device.ID = &jid
	device.Account = &waAdv.ADVSignedDeviceIdentity{
		Details:             []byte("fixture"),
		AccountSignature:    make([]byte, 64),
		AccountSignatureKey: make([]byte, 32),
		DeviceSignature:     make([]byte, 64),
	}
	if err := device.Save(ctx); err != nil {
		t.Fatal("could not save synthetic device")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second := open()
	restored, err := second.GetDevice(ctx, jid)
	if err != nil || restored == nil || restored.GetJID() != jid || restored.RegistrationID != device.RegistrationID ||
		*restored.IdentityKey.Pub != *device.IdentityKey.Pub || *restored.NoiseKey.Pub != *device.NoiseKey.Pub {
		t.Fatal("device identity did not survive reopening PostgreSQL")
	}
	interruptHandshake(t, restored)
	if devices, err := second.GetAllDevices(ctx); err != nil || len(devices) != 1 || devices[0].GetJID() != jid {
		t.Fatal("reconnect changed device ownership")
	}
}

// Route every HTTP path to loopback, without relying on proxy or DNS settings.
type loopback struct {
	target    *url.URL
	transport http.RoundTripper
}

func (l loopback) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.URL.Scheme = l.target.Scheme
	r.URL.Host = l.target.Host
	r.Host = l.target.Host
	return l.transport.RoundTrip(r)
}

func interruptHandshake(t *testing.T, device *store.Device) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var hellos atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{"web.whatsapp.com"}})
		if err != nil {
			t.Error("websocket upgrade failed")
			return
		}
		defer conn.CloseNow()
		kind, frame, err := conn.Read(ctx)
		if err != nil || kind != websocket.MessageBinary || !bytes.HasPrefix(frame, socket.WAConnHeader) {
			t.Error("missing client hello")
			return
		}
		hellos.Add(1)
		// End the transport before any WhatsApp server response or authentication.
	}))
	defer server.Close()
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	httpClient := &http.Client{Transport: loopback{target, server.Client().Transport}}
	client := whatsmeow.NewClient(device, nil)
	client.EnableAutoReconnect = false
	client.DisableLoginAutoReconnect = true
	client.SetPreLoginHTTPClient(httpClient)
	client.SetWebsocketHTTPClient(httpClient)
	client.SetMediaHTTPClient(httpClient)
	err = client.ConnectContext(ctx)
	client.Disconnect()
	if err == nil || ctx.Err() != nil || client.IsConnected() || client.IsLoggedIn() || hellos.Load() != 1 {
		t.Fatal("interrupted handshake must fail closed after one attempt")
	}
}
