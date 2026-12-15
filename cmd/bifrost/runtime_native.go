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
func runNativeRuntime(ctx context.Context, store *postgres.Store, n config.NativeRuntime, pages history.WhatsApp, feed statuses.WhatsApp, transport http.RoundTripper) error {
	c := n.Runtime
	if store == nil || n.DeviceURL == "" || n.ExpectedPhone == "" || c.WebhookSecret != "" || pages == nil || feed == nil || c.OpenWAURL != "" || c.OpenWAKey != "" || !serviceOptions(c, transport).valid() {
		return delivery.ErrInvalid
	}
	if err := validateRuntimeIdentity(ctx, store, c); err != nil {
		return err
	}
	pin, err := devicestore.CheckInbox(ctx, store, c.AccountID, n.DeviceURL, n.ExpectedPhone, c.EncryptionKey)
	if err != nil {
		return errors.New("native device checkpoint verification failed")
	}
	settings := devicestore.RuntimeConfig{Account: c.AccountID, Session: c.OpenWASession, DeviceDSN: n.DeviceURL, Fingerprint: pin, Key: c.EncryptionKey, MaxBytes: c.MaxBytes}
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
