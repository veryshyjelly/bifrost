package main

import (
	"context"
	"errors"
	"net"
	"net/http"

	"github.com/veryshyjelly/bifrost/internal/config"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/history"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow/devicestore"
	"github.com/veryshyjelly/bifrost/internal/statuses"
)

type nativeRuntime struct {
	generation runtimeWhatsApp
	pages      history.WhatsApp
	feed       statuses.WhatsApp
}

// Isolated composition only. No CLI or environment selection until native
// history and Status snapshots can be supplied without gateway dependencies.
func runNativeRuntime(ctx context.Context, store *postgres.Store, c config.Runtime, dsn string, pin [32]byte, pages history.WhatsApp, feed statuses.WhatsApp, transport http.RoundTripper) error {
	if store == nil || dsn == "" || pin == [32]byte{} || pages == nil || feed == nil || c.OpenWAURL != "" || c.OpenWAKey != "" || !serviceOptions(c, transport).valid() {
		return delivery.ErrInvalid
	}
	if err := validateRuntimeIdentity(ctx, store, c); err != nil {
		return err
	}
	settings := devicestore.RuntimeConfig{Account: c.AccountID, Session: c.OpenWASession, DeviceDSN: dsn, Fingerprint: pin, Key: c.EncryptionKey, MaxBytes: c.MaxBytes}
	// Preserve a previously acknowledged release pause across a fresh client.
	paced := newPacedRuntime(store, c)
	return devicestore.RunInbox(ctx, store, settings, func(active context.Context, g *whatsmeow.Generation) error {
		listener, err := net.Listen("tcp", c.ListenAddress())
		if err != nil {
			return errors.New("cannot bind bridge HTTP port")
		}
		defer listener.Close()
		return serveOwnedRuntime(active, store, c, listener, transport, nil, &nativeRuntime{g, pages, feed}, paced)
	})
}
