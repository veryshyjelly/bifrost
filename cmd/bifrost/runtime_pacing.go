package main

import (
	"context"
	"sync"
	"time"

	"github.com/veryshyjelly/bifrost/internal/delivery"
)

// Pace admissions between jobs, as the baseline queue tick did. Never sleep
// after a claim or beneath a provider attempt: that would consume its lease
// or turn cancellation before transmission into an uncertain send.
type runtimePacedStore struct {
	delivery.WorkerStore
	mu              sync.Mutex
	interval        time.Duration
	next            time.Time
	now             func() time.Time
	maintenance     func(context.Context) bool
	nextMaintenance time.Time
	pauseRequest    chan struct{}
	pauseUntil      time.Time
}

// Only the worker can acknowledge a request, on its first claim after it has
// finished the active handler and persisted its outcome. Never queue a pause
// for later if the caller has already timed out.
func (s *runtimePacedStore) pause(ctx context.Context) bool {
	select {
	case s.pauseRequest <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

// Keep native recipient recovery subject to an acknowledged release pause.
func (s *runtimePacedStore) allowPrivateRetry() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.now().Before(s.pauseUntil)
}

func (s *runtimePacedStore) Claim(ctx context.Context, lease time.Duration) (delivery.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if now.Before(s.pauseUntil) {
		return delivery.Job{}, delivery.ErrNoJob
	}
	select {
	case <-s.pauseRequest:
		s.pauseUntil = s.now().Add(90 * time.Second)
		return delivery.Job{}, delivery.ErrNoJob
	default:
	}
	if now.Before(s.next) {
		return delivery.Job{}, delivery.ErrNoJob
	}
	// No job is active in the single-worker runtime. Use a separate tick so
	// maintenance never consumes a new claim's timeout or lease.
	if s.maintenance != nil && !s.now().Before(s.nextMaintenance) {
		delay := time.Hour
		if s.maintenance(ctx) {
			// Let ordinary claims proceed between batches, even under load.
			delay = time.Second
		}
		s.nextMaintenance = s.now().Add(delay)
		return delivery.Job{}, delivery.ErrNoJob
	}
	job, err := s.WorkerStore.Claim(ctx, lease)
	if err == nil {
		s.next = s.now().Add(s.interval)
	}
	return job, err
}
