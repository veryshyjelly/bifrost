package main

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/attachments"
	"github.com/veryshyjelly/bifrost/internal/config"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/httpserver"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/ingress"
	"github.com/veryshyjelly/bifrost/internal/operations"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	"github.com/veryshyjelly/bifrost/internal/providers/openwa"
	"github.com/veryshyjelly/bifrost/internal/retained"
	"github.com/veryshyjelly/bifrost/internal/statuses"
)

// runRuntime verifies persistent identity and opens the listener before handing
// ownership of the active lifecycle to serveRuntime. It never applies migrations.
func runRuntime(ctx context.Context, c config.Runtime) error {
	call, finish := context.WithTimeout(ctx, 15*time.Second)
	store, err := postgres.Open(call, c.DatabaseURL)
	finish()
	if err != nil {
		return err
	}
	defer store.Close()
	if _, err := store.InitializeIdentity(ctx, c.AccountID, c.EncryptionKey); err != nil {
		return errors.New("runtime identity/key verification failed; migrate explicitly before startup")
	}
	listener, err := net.Listen("tcp", c.ListenAddress())
	if err != nil {
		return errors.New("cannot bind bridge HTTP port")
	}
	defer listener.Close()
	return serveRuntime(ctx, store, c, listener, nil)
}

// serveRuntime is the explicit dispatch boundary. Diagnostic serve never calls
// it. All shutdown paths join work before releasing account ownership.
func serveRuntime(ctx context.Context, store *postgres.Store, c config.Runtime, listener net.Listener, transport http.RoundTripper) error {
	if err := validateRuntimeIdentity(ctx, store, c); err != nil {
		return err
	}
	call, finish := context.WithTimeout(ctx, 10*time.Second)
	lease, err := store.AcquireRuntimeLease(call, c.AccountID)
	finish()
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := lease.Close(cleanup); err != nil {
			slog.Error("runtime ownership release failed")
		}
	}()
	return serveOwnedRuntime(ctx, store, c, listener, transport, lease, nil, newPacedRuntime(store, c))
}

func newPacedRuntime(store *postgres.Store, c config.Runtime) *runtimePacedStore {
	return &runtimePacedStore{WorkerStore: store, interval: c.DeliveryInterval, now: time.Now, pauseRequest: make(chan struct{})}
}

func serviceOptions(c config.Runtime, transport http.RoundTripper) runtimeServiceOptions {
	// A restored local Bot API can retain the previous callback IP. Use a
	// distinct Telegram DNS name without changing OpenWA subscription ownership.
	telegramCallback := c.TelegramCallback
	if telegramCallback == "" {
		telegramCallback = c.Callback
	}
	return runtimeServiceOptions{
		Account: c.AccountID, Session: c.OpenWASession, OpenWAURL: c.OpenWAURL, OpenWAKey: c.OpenWAKey,
		TelegramURL: c.TelegramURL, CloudURL: c.CloudURL, MasterToken: c.MasterToken, Callback: c.Callback, TelegramCallback: telegramCallback, AdminToken: c.AdminToken,
		MediaRoot: c.MediaRoot, TelegramRoot: c.TelegramRoot, Cron: c.SyncCron, Timezone: c.SyncTimezone,
		Owner: c.OwnerID, Management: c.ManagementChatID, MaxBytes: c.MaxBytes, HistoryLimit: c.HistoryLimit,
		CommandTTL: int(c.CommandTTL / time.Second), ControlTTL: int(c.ControlTTL / time.Second), Key: c.EncryptionKey,
		Codec: attachments.CodecOptions{Python: c.Python, Chromium: c.Chromium, NoSandbox: c.NoSandbox}, Transport: transport,
	}
}

// A native generation already owns and monitors both databases. Only the
// gateway path takes a standalone lease and manages an OpenWA subscription.
func serveOwnedRuntime(ctx context.Context, store *postgres.Store, c config.Runtime, listener net.Listener, transport http.RoundTripper, lease *postgres.RuntimeLease, native *nativeRuntime, paced *runtimePacedStore) error {
	if (lease == nil) == (native == nil) {
		return delivery.ErrInvalid
	}
	input, err := ingress.New(ingress.Options{NativeWhatsApp: native != nil, AccountID: c.AccountID, SessionID: c.OpenWASession, WebhookSecret: c.WebhookSecret, AdminToken: c.AdminToken, OwnerID: c.OwnerID, ManagementChatID: c.ManagementChatID, MasterBotID: c.MasterBotID}, store)
	if err != nil {
		return err
	}
	options := serviceOptions(c, transport)
	var services *runtimeServices
	var wa *openwa.Client
	if native != nil {
		options.NativeInboxBlocked = native.inboxBlocked
		options.NativeInboxIsolated = native.inboxIsolated
		services, err = composeNativeServices(ctx, store, options, native.generation, native.pages)
	} else {
		services, err = composeRuntimeServices(store, options)
		if err == nil {
			wa, err = openwa.New(c.OpenWAURL, c.OpenWAKey, transport)
		}
	}
	if err != nil {
		return err
	}
	var ready atomic.Bool
	httpOptions := httpserver.Options{Ingress: input, Ready: ready.Load, Pause: paced.pause, NativeInboxBlocked: options.NativeInboxBlocked, NativeInboxIsolated: options.NativeInboxIsolated}
	server := &http.Server{Handler: httpserver.Handler(store, c.AdminToken, httpOptions), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second}
	work, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var tasks sync.WaitGroup
	launch := func(task func(context.Context) error) {
		tasks.Go(func() {
			err := task(work)
			if work.Err() == nil {
				if err == nil {
					err = errors.New("runtime task stopped unexpectedly")
				}
				cancel(err)
			}
		})
	}
	// Accept durable ingress during bootstrap while readiness remains false.
	// Ordinary delivery starts only after bot verification and callback setup.
	launch(func(context.Context) error {
		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			return errors.New("runtime HTTP server failed")
		}
		return nil
	})
	if lease != nil {
		launch(func(ctx context.Context) error { return monitorRuntimeLease(ctx, lease) })
	}
	sweep := services.Assets.NewSweep()
	defer sweep.Close()
	startErr := func() error {
		var state *sdk.SessionResponse
		var err error
		if native != nil {
			state, err = native.generation.Session(work, c.OpenWASession)
		} else {
			state, err = waitForSession(work, c.OpenWASession, wa.Session)
		}
		if err != nil {
			return err
		}
		startup, done := context.WithTimeout(work, 10*time.Minute)
		defer done()
		self, found, err := store.SelfIdentity(startup, c.AccountID)
		if err != nil {
			return errors.New("cannot verify saved WhatsApp identity")
		}
		if found {
			if state.Phone == nil {
				return errors.New("OpenWA did not provide its account phone identity")
			}
			phone, ok := identity.PhoneID(*state.Phone)
			if !ok || phone != self {
				return errors.New("OpenWA account differs from the retained WhatsApp identity")
			}
		}
		if err := services.bootstrapBots(startup, store, c.AccountID, c.MasterToken); err != nil {
			return err
		}
		if err := services.verifyBots(startup, store, c.AccountID, strings.TrimRight(options.TelegramCallback, "/"), c.AdminToken); err != nil {
			return err
		}
		if wa != nil {
			events := []string{sdk.EventMessageReceived, sdk.EventMessageSent, sdk.EventMessageEdited, sdk.EventMessageRevoked, sdk.EventMessageReaction, sdk.EventPollVote, sdk.EventStatusReceived, sdk.EventSessionStatus, sdk.EventSessionDisconnected, sdk.EventMessageFailed}
			if err := wa.EnsureWebhook(startup, c.OpenWASession, strings.TrimRight(c.Callback, "/")+"/webhooks/openwa", c.WebhookSecret, events); err != nil {
				return errors.New("OpenWA callback setup failed")
			}
			if _, err := store.QueueStatusStartup(startup, c.AccountID, "status-startup:"+rand.Text(), statuses.Settings{Session: c.OpenWASession, OwnerID: c.OwnerID, Management: c.ManagementChatID, CommandTTL: int(c.CommandTTL / time.Second), ControlTTL: int(c.ControlTTL / time.Second), NoticeTTL: int(c.CommandTTL / time.Second)}); err != nil {
				return errors.New("cannot admit Status startup refresh")
			}
		}
		if err := store.ConfigureOperationNotices(startup, c.AccountID, operations.Settings{Session: c.OpenWASession, SyncCron: c.SyncCron, SyncTimezone: c.SyncTimezone, OwnerID: c.OwnerID, Management: c.ManagementChatID, CommandTTL: int(c.CommandTTL / time.Second), ControlTTL: int(c.ControlTTL / time.Second), NoticeTTL: int(c.CommandTTL / time.Second), Configured: true}); err != nil {
			return errors.New("cannot enable operational notices")
		}
		var nextNoticeCheck time.Time
		paced.maintenance = func(ctx context.Context) bool {
			ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			now := time.Now()
			// A media pass may span many ticks. Check notices only once per hour.
			if !now.Before(nextNoticeCheck) {
				nextNoticeCheck = now.Add(time.Hour)
				if n, err := store.RetireUncertainNotices(ctx, c.AccountID); err != nil {
					slog.Warn("notice retirement deferred")
				} else if n > 0 {
					slog.Info("retired uncertain informational notices", "count", n)
				}
			}
			candidates, more, err := sweep.Next(ctx, now)
			if err != nil {
				slog.Warn("media scan deferred")
			}
			if len(candidates) == 0 {
				return more
			}
			hashes, err := store.DeliveredMediaHashes(ctx, c.AccountID, candidates)
			if err != nil {
				slog.Warn("delivered media check deferred")
				return more
			}
			removed, err := services.Assets.ExpireDelivered(ctx, hashes)
			if err != nil {
				slog.Warn("delivered media cleanup deferred")
			}
			if removed > 0 {
				slog.Info("expired delivered media", "count", removed)
			}
			return more
		}
		worker, err := delivery.NewWorker(paced, runtimeDiagnosticHandlers(services.Handlers, slog.Default()), delivery.WorkerOptions{Concurrency: 1, PollEvery: 100 * time.Millisecond, Report: func(r delivery.Report) {
			slog.Info("delivery state", "job", r.JobID, "state", r.State, "reason", r.Reason)
		}})
		if err != nil {
			return err
		}
		ready.Store(true)
		launch(worker.Run)
		launch(func(ctx context.Context) error { return services.Metadata.Schedule(ctx, c.AccountID, ready.Load) })
		slog.Info("dispatch runtime started", "port", c.Port, "configured", true)
		return nil
	}()
	if startErr != nil {
		cancel(startErr)
	} else {
		<-work.Done()
	}
	// Stop advertising readiness before draining HTTP and joining all tasks;
	// the deferred ownership release must remain after this shutdown sequence.
	ready.Store(false)
	cancel(nil)
	shutdown, done := context.WithTimeout(context.Background(), 10*time.Second)
	shutdownErr := server.Shutdown(shutdown)
	done()
	if shutdownErr != nil {
		_ = server.Close()
	}
	tasks.Wait()
	if shutdownErr != nil {
		return errors.New("runtime HTTP shutdown deadline exceeded")
	}
	if ctx.Err() != nil {
		return nil
	}
	return context.Cause(work)
}

func validateRuntimeIdentity(ctx context.Context, store *postgres.Store, c config.Runtime) error {
	retained, found, err := store.RetainedRuntimeConfiguration(ctx, c.AccountID, c.EncryptionKey)
	if err != nil {
		return errors.New("cannot verify retained runtime configuration")
	}
	if !found {
		return nil
	}
	if !matchesRetainedIdentity(c, retained) {
		return errors.New("runtime identity credentials differ from the retained account configuration")
	}
	return nil
}

func monitorRuntimeLease(ctx context.Context, lease *postgres.RuntimeLease) error {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			call, done := context.WithTimeout(ctx, 3*time.Second)
			err := lease.Check(call)
			done()
			if err != nil {
				return postgres.ErrRuntimeLeaseLost
			}
		}
	}
}

func matchesRetainedIdentity(c config.Runtime, saved retained.Configuration) bool {
	return saved.OwnerID() == c.OwnerID && saved.ManagementChatID() == c.ManagementChatID && saved.MasterID() == c.MasterBotID && saved.Value("TELEGRAM_MASTER_TOKEN") == c.MasterToken && saved.Value("BRIDGE_ADMIN_TOKEN") == c.AdminToken && saved.Value("OPENWA_WEBHOOK_SECRET") == c.WebhookSecret
}
