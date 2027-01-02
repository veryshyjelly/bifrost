package main

import (
	"context"
	"errors"
	"net"
	"net/http"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/config"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/history"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow"
	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow/demand"
	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow/devicestore"
)

var errNativeCheckpoint = errors.New("native device checkpoint verification failed")

type nativeRuntime struct {
	generation    runtimeWhatsApp
	pages         history.WhatsApp
	inboxBlocked  func() bool
	inboxIsolated func() int64
}

// Each caller verifies its own retained identity before entering this path.
func runNativeRuntime(ctx context.Context, store *postgres.Store, n config.NativeRuntime, pages history.WhatsApp, transport http.RoundTripper) error {
	c := n.Runtime
	if store == nil || n.DeviceURL == "" || n.ExpectedPhone == "" || c.WebhookSecret != "" || pages == nil || c.OpenWAURL != "" || c.OpenWAKey != "" || !serviceOptions(c, transport).valid() {
		return delivery.ErrInvalid
	}
	pin, err := devicestore.CheckInbox(ctx, store, c.AccountID, n.DeviceURL, n.ExpectedPhone, c.EncryptionKey)
	if err != nil {
		return errNativeCheckpoint
	}
	health := new(devicestore.InboxHealth)
	settings := devicestore.RuntimeConfig{Health: health, Account: c.AccountID, Session: c.OpenWASession, DeviceDSN: n.DeviceURL, Fingerprint: pin, Key: c.EncryptionKey, MaxBytes: c.MaxBytes}
	// Preserve a previously acknowledged release pause across a fresh client.
	paced := newPacedRuntime(store, c)
	settings.AllowPrivateRetry = paced.allowPrivateRetry
	return devicestore.RunInbox(ctx, store, settings, func(active context.Context, g *whatsmeow.Generation) error {
		listener, err := net.Listen("tcp", c.ListenAddress())
		if err != nil {
			return errors.New("cannot bind bridge HTTP port")
		}
		defer listener.Close()
		return serveOwnedRuntime(active, store, c, listener, transport, nil, &nativeRuntime{generation: g, pages: pages, inboxBlocked: health.Blocked, inboxIsolated: health.Isolated}, paced)
	})
}

// The SDK requests predecessors only. Until a phone-supplied newest row can
// be verified, fail the authorized read without holding live delivery or
// substituting local content. Previously frozen deliveries do not call this.
type unavailablePhoneHistory struct{}

func (unavailablePhoneHistory) History(context.Context, history.Request) ([]sdk.ChatHistoryMessage, error) {
	return nil, demand.ErrIncomplete
}
