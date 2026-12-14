package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"sync/atomic"
	"time"
)

// These events describe the whole session, not attribution of individual rows.
type offlineSync struct {
	before             time.Time
	preview, completed atomic.Bool
	done               chan struct{}
}

func (s *offlineSync) complete() {
	if s.completed.CompareAndSwap(false, true) {
		close(s.done)
	}
}
func (s *offlineSync) report(out io.Writer) {
	fmt.Fprintf(out, "offline_preview=%t offline_completed=%t\n", s.preview.Load(), s.completed.Load())
}

// No client exists during this step. The operator sends from a distinct
// account and confirms receipts before the lab may connect.
func (l *listener) prepareOffline(ctx context.Context, in io.Reader, console io.Writer) bool {
	challenge := "CONNECT AND REQUEST ONCE " + rand.Text()[:10]
	fmt.Fprintln(console, "Secondary disconnected. Send separately, 5 seconds apart:", l.codes)
	fmt.Fprintln(console, "After three receipts and at least two more seconds, type:", challenge)
	answer := make(chan bool, 1)
	go func() {
		line, err := bufio.NewReader(io.LimitReader(in, 128)).ReadString('\n')
		answer <- err == nil && line == challenge+"\n"
	}()
	select {
	case <-ctx.Done():
		return false
	case ok := <-answer:
		if !ok || ctx.Err() != nil {
			return false
		}
		l.offline = &offlineSync{before: time.Now().Truncate(time.Second), done: make(chan struct{})}
		return true
	}
}
