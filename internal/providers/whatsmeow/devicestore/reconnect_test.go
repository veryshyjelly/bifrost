package devicestore

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

type fakeClient struct {
	handler whatsmeow.EventHandler
	start   func(context.Context) error
	closed  bool
}

func (c *fakeClient) ConnectContext(ctx context.Context) error        { return c.start(ctx) }
func (c *fakeClient) Disconnect()                                     { c.closed = true }
func (c *fakeClient) IsLoggedIn() bool                                { return !c.closed }
func (c *fakeClient) IsConnected() bool                               { return !c.closed }
func (c *fakeClient) AddEventHandler(h whatsmeow.EventHandler) uint32 { c.handler = h; return 1 }
func (c *fakeClient) RemoveEventHandler(uint32) bool                  { c.handler = nil; return true }

func TestFreshGeneration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var last *fakeClient
		var retired func() error
		var stale whatsmeow.EventHandler
		var loads, calls int
		load := func() (*Session, error) {
			loads++
			if last != nil && (!last.closed || last.handler != nil) {
				t.Fatal("client not drained")
			}
			return &Session{check: func() error { return nil }}, nil
		}
		factory := func(ctx context.Context, s *Session) client {
			c := &fakeClient{}
			last = c
			c.start = func(context.Context) error {
				if loads == 1 {
					return whatsmeow.ErrHandshakeTimeout
				}
				c.handler(&events.Connected{})
				return nil
			}
			return c
		}
		err := supervise(t.Context(), load, factory, func(ctx context.Context, check func() error) error {
			calls++
			if check() != nil {
				t.Fatal("active generation refused")
			}
			if calls == 1 {
				retired = check
				stale = last.handler
				last.handler(&events.Disconnected{})
				<-ctx.Done()
				time.Sleep(time.Second)
				return ctx.Err()
			}
			stale(&events.LoggedOut{})
			if retired() == nil || check() != nil {
				t.Fatal("stale callback crossed generations")
			}
			return nil
		})
		if err != nil || calls != 2 || loads != 3 || !last.closed || time.Since(start) != 4*time.Second {
			t.Fatal("unexpected lifecycle", err, calls, loads, time.Since(start))
		}
	})
}

func TestTerminalSession(t *testing.T) {
	for _, tc := range []struct {
		name  string
		event any
	}{
		{"logout", &events.LoggedOut{}}, {"replaced", &events.StreamReplaced{}}, {"pairing", &events.QR{}}, {"refusal", &events.ConnectFailure{}}, {"manual", &events.ManualLoginReconnect{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &fakeClient{}
			c.start = func(context.Context) error { c.handler(&events.Connected{}); return nil }
			attempts := 0
			err := supervise(t.Context(), func() (*Session, error) {
				attempts++
				if attempts > 1 {
					t.Fatal("terminal event retried")
				}
				return &Session{check: func() error { return nil }}, nil
			}, func(context.Context, *Session) client { return c }, func(ctx context.Context, check func() error) error {
				c.handler(&events.Disconnected{})
				c.handler(tc.event)
				return ctx.Err()
			})
			if !errors.Is(err, ErrSessionStopped) || !c.closed || StopReason(err) == "" {
				t.Fatal("terminal event ignored", err)
			}
		})
	}
}

func TestLeaseLossStopsReconnect(t *testing.T) {
	for _, phase := range []string{"dial", "backoff", "active"} {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				time.AfterFunc(500*time.Millisecond, func() { cancel(ErrLease) })
				c := &fakeClient{}
				c.start = func(ctx context.Context) error {
					switch phase {
					case "dial":
						<-ctx.Done()
						return ctx.Err()
					case "backoff":
						return whatsmeow.ErrHandshakeTimeout
					}
					c.handler(&events.Connected{})
					return nil
				}
				attempts := 0
				err := supervise(ctx, func() (*Session, error) { attempts++; return &Session{check: func() error { return nil }}, nil }, func(context.Context, *Session) client { return c }, func(ctx context.Context, check func() error) error {
					if phase != "active" {
						t.Fatal("admitted before authentication")
					}
					<-ctx.Done()
					if !errors.Is(check(), ErrLease) {
						t.Fatal("lease loss ignored")
					}
					return ctx.Err()
				})
				if !errors.Is(err, ErrLease) || attempts != 1 || !c.closed {
					t.Fatal("lease failure", err, attempts)
				}
			})
		})
	}
}

func TestStopReasonSanitized(t *testing.T) {
	for _, tc := range []struct {
		event any
		want  string
	}{
		{&events.ConnectFailure{Message: "private", Reason: events.ConnectFailureBadUserAgent}, "user-agent-rejected"},
		{&events.StreamError{Code: "private"}, "stream-error"},
		{&events.StreamReplaced{}, "stream-replaced"},
		{&events.LoggedOut{}, "logged-out"},
		{nil, "dial-or-handshake-failed"},
	} {
		c := &fakeClient{}
		c.start = func(context.Context) error {
			if tc.event != nil {
				c.handler(tc.event)
			}
			return errors.New("private")
		}
		err := attempt(t.Context(), &Session{check: func() error { return nil }}, func(context.Context) (client, Online, error) { return c, nil, nil })
		if !errors.Is(err, ErrSessionStopped) || StopReason(err) != tc.want || err.Error() != ErrSessionStopped.Error()+": "+tc.want {
			t.Fatal("incorrect terminal classification", tc.want)
		}
	}
}

func TestTransientServerFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var clients []*fakeClient
		err := supervise(t.Context(), func() (*Session, error) {
			if len(clients) > 0 && !clients[len(clients)-1].closed {
				t.Fatal("overlapping sockets")
			}
			return &Session{check: func() error { return nil }}, nil
		}, func(context.Context, *Session) client {
			c := &fakeClient{}
			clients = append(clients, c)
			c.start = func(context.Context) error {
				switch len(clients) {
				case 1:
					c.handler(&events.ConnectFailure{Reason: events.ConnectFailureInternalServerError})
				case 2:
					c.handler(&events.ConnectFailure{Reason: events.ConnectFailureServiceUnavailable})
				default:
					c.handler(&events.Connected{})
				}
				return nil
			}
			return c
		}, func(ctx context.Context, check func() error) error {
			if len(clients) != 3 || check() != nil {
				t.Fatal("dispatch before authenticated recovery")
			}
			return nil
		})
		if err != nil || len(clients) != 3 || time.Since(start) != 3*time.Second {
			t.Fatal("transient reconnect", err)
		}
	})
	c := &fakeClient{}
	c.start = func(context.Context) error {
		c.handler(&events.ConnectFailure{Reason: events.ConnectFailureServiceUnavailable})
		c.handler(&events.LoggedOut{})
		return nil
	}
	err := attempt(t.Context(), &Session{check: func() error { return nil }}, func(context.Context) (client, Online, error) { return c, nil, nil })
	if StopReason(err) != "logged-out" {
		t.Fatal("logout lost to temporary failure")
	}
}
