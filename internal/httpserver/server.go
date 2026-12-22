package httpserver

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"sort"
	"time"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/recovery"
)

// Store contains only the diagnostic and reviewed-recovery operations needed by HTTP.
type Store interface {
	Counts(context.Context) (map[string]int64, error)
	Review(context.Context, int64, bool, bool) error
}

// Options injects optional ingress and readiness without starting dispatch.
// A nil Ready callback reports unconfigured; only the first Options is used.
type Options struct {
	NativeInboxBlocked  func() bool
	NativeInboxIsolated func() int64
	Ingress             http.Handler
	Ready               func() bool
	Pause               func(context.Context) bool
}

// Handler exposes diagnostics, manual review and optional durable provider ingress.
func Handler(store Store, admin string, options ...Options) http.Handler {
	mux := http.NewServeMux()
	var input http.Handler
	ready := func() bool { return false }
	if len(options) > 0 {
		input = options[0].Ingress
		if options[0].Ready != nil {
			ready = options[0].Ready
		}
	}
	write := func(w http.ResponseWriter, status int, value any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(value)
	}
	if input != nil {
		mux.Handle("/webhooks/", input)
		mux.Handle("/v1/management", input)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		write(w, 404, map[string]string{"error": "Not found"})
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		write(w, 200, map[string]any{"status": "ok", "configured": ready(), "ingress": input != nil})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		configured := ready()
		status := http.StatusOK
		if !configured {
			status = http.StatusServiceUnavailable
		}
		write(w, status, map[string]bool{"configured": configured})
	})
	auth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if len(admin) < 32 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+admin)) != 1 {
				write(w, 401, map[string]string{"error": "Unauthorized"})
				return
			}
			next(w, r)
		}
	}
	if len(options) > 0 && options[0].Pause != nil {
		pause := options[0].Pause
		mux.HandleFunc("POST /v1/release/pause", auth(func(w http.ResponseWriter, r *http.Request) {
			peer, err := netip.ParseAddrPort(r.RemoteAddr)
			if err != nil || !peer.Addr().IsLoopback() {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			if !ready() || !pause(ctx) || !ready() {
				w.WriteHeader(http.StatusConflict)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}))
	}
	mux.HandleFunc("GET /v1/status", auth(func(w http.ResponseWriter, r *http.Request) {
		counts, err := store.Counts(r.Context())
		if err != nil {
			write(w, 503, map[string]string{"error": "Database unavailable"})
			return
		}
		type row struct {
			State string `json:"state"`
			Count int64  `json:"count"`
		}
		rows := make([]row, 0, len(counts))
		for state, count := range counts {
			rows = append(rows, row{state, count})
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].State < rows[j].State })
		out := map[string]any{"configured": ready(), "ingress": input != nil, "jobs": rows}
		if len(options) > 0 && options[0].NativeInboxBlocked != nil {
			out["nativeInboxBlocked"] = options[0].NativeInboxBlocked()
		}
		if len(options) > 0 && options[0].NativeInboxIsolated != nil {
			out["nativeInboxIsolated"] = options[0].NativeInboxIsolated()
		}
		write(w, 200, out)
	}))
	mux.HandleFunc("POST /v1/review", auth(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		var body struct {
			Job     int64  `json:"job"`
			Action  string `json:"action"`
			Confirm bool   `json:"confirmNoDelivery"`
		}
		decoder := json.NewDecoder(r.Body)
		if err := decoder.Decode(&body); err != nil {
			var tooLarge *http.MaxBytesError
			status := 400
			if errors.As(err, &tooLarge) {
				status = 413
			}
			write(w, status, map[string]string{"error": "Invalid review JSON"})
			return
		}
		if decoder.Decode(new(any)) != io.EOF {
			write(w, 400, map[string]string{"error": "Expected one JSON object"})
			return
		}
		if body.Job <= 0 || (body.Action != "retry" && body.Action != "skip") {
			write(w, 400, map[string]string{"error": "Choose retry or skip for an existing failed/uncertain job"})
			return
		}
		err := store.Review(r.Context(), body.Job, body.Action == "retry", body.Confirm)
		switch {
		case errors.Is(err, delivery.ErrUncertain):
			write(w, 409, map[string]string{"error": "Inspect both chats and explicitly confirmNoDelivery before retrying"})
		case errors.Is(err, delivery.ErrInvalid):
			write(w, 400, map[string]string{"error": "Choose an existing failed/uncertain job"})
		case err != nil:
			write(w, 500, map[string]string{"error": "Internal error"})
		default:
			write(w, 200, map[string]bool{"accepted": true})
		}
	}))
	if topics, ok := store.(recovery.Topics); ok {
		topicReviewRoutes(mux, topics, auth, write)
	}
	return mux
}
