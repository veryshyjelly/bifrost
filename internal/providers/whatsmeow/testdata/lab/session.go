package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

type counters struct{ statuses, bootstrap, polls, votes, retries, notices, rejected, other, overflow atomic.Int64 }

func (s *counters) report(out io.Writer) {
	fmt.Fprintf(out, "status_events=%d status_notices=%d polls=%d votes=%d media_replies=%d history_notices=%d rejected_scope=%d other_sync=%d overflow=%d\n", s.statuses.Load(), s.bootstrap.Load(), s.polls.Load(), s.votes.Load(), s.retries.Load(), s.notices.Load(), s.rejected.Load(), s.other.Load(), s.overflow.Load())
}

type marker struct {
	index int
	info  types.MessageInfo
}
type listener struct {
	offline  *offlineSync
	delayed  bool
	own, alt types.JID
	since    time.Time
	codes    [3]string
	marks    chan marker
	pages    chan *waE2E.HistorySyncNotification
	active   atomic.Bool
	stats    counters
}

func (l *listener) self(j types.JID) bool {
	return !j.IsEmpty() && (j.ToNonAD() == l.own || j.ToNonAD() == l.alt)
}
func text(m *waE2E.Message) string {
	if m.GetConversation() != "" {
		return m.GetConversation()
	}
	return m.GetExtendedTextMessage().GetText()
}
func (l *listener) message(e *events.Message) {
	i, m := e.Info, e.Message
	if i.Chat == types.StatusBroadcastJID {
		l.stats.statuses.Add(1)
		return
	}
	if m.GetPollCreationMessage() != nil || m.GetPollCreationMessageV2() != nil || m.GetPollCreationMessageV3() != nil {
		l.stats.polls.Add(1)
	}
	if m.GetPollUpdateMessage() != nil {
		l.stats.votes.Add(1)
	}
	if n := m.GetProtocolMessage().GetHistorySyncNotification(); n != nil {
		l.stats.notices.Add(1)
		if i.IsGroup || !i.IsFromMe || !l.self(i.Sender) {
			l.stats.rejected.Add(1)
			return
		}
		if n.GetSyncType() == waE2E.HistorySyncType_INITIAL_STATUS_V3 {
			l.stats.bootstrap.Add(1)
		}
		if n.GetSyncType() != waE2E.HistorySyncType_ON_DEMAND {
			l.stats.other.Add(1)
			return
		}
		if l.active.Load() {
			select {
			case l.pages <- proto.CloneOf(n):
			default:
				l.stats.overflow.Add(1)
			}
		}
		return
	}
	if l.offline != nil && !i.Timestamp.Before(l.offline.before) {
		return
	}
	if l.marks == nil || i.IsGroup || i.IsFromMe ||
		i.Chat.IsEmpty() || l.self(i.Chat) || i.Chat != i.Sender.ToNonAD() ||
		(i.Chat.Server != types.HiddenUserServer && i.Chat.Server != types.DefaultUserServer) ||
		i.Category != "" || i.ID == "" || i.Timestamp.Before(l.since) ||
		e.IsEdit || e.IsViewOnce || e.IsEphemeral || e.SourceWebMsg != nil || e.RawMessage.GetDeviceSentMessage() != nil {
		return
	}
	for idx, code := range l.codes {
		if code != "" && text(m) == code {
			select {
			case l.marks <- marker{idx, i}:
			default:
				l.stats.overflow.Add(1)
			}
			return
		}
	}
}

func listen(parent context.Context, d *store.Device, valid func() bool, mode string, in io.Reader, out, console io.Writer) string {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	l := &listener{own: d.GetJID().ToNonAD(), alt: d.GetLID().ToNonAD(), since: time.Now().Truncate(time.Second)}
	defer l.stats.report(out)
	l.delayed = mode == "history-delayed"
	if mode == "history" || l.delayed || mode == "history-offline" {
		l.marks = make(chan marker, 6)
		l.pages = make(chan *waE2E.HistorySyncNotification, maxReplies)
		for i := range l.codes {
			l.codes[i] = rand.Text()[:10]
		}
	}
	if mode == "history-offline" {
		if !l.prepareOffline(ctx, in, console) {
			return "offline-not-confirmed"
		}
		defer l.offline.report(out)
	}
	store.SetOSInfo("Bifrost Test", [3]uint32{1, 0, 0})
	c := whatsmeow.NewClient(d, nil)
	c.BackgroundEventCtx = ctx
	c.EnableAutoReconnect = false
	c.InitialAutoReconnect = false
	c.DisableLoginAutoReconnect = true
	c.ManualHistorySyncDownload = true
	c.DisableManualHistorySyncReceipt = true
	c.AutomaticMessageRerequestFromPhone = false
	c.SynchronousAck = true
	c.PrePairCallback = func(types.JID, string, string) bool { return false }
	c.PreRetryCallback = func(*events.Receipt, types.MessageID, int, *waE2E.Message) bool { return false }
	c.SetMediaHTTPClient(&http.Client{Transport: boundedTransport{}, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }})
	ready := make(chan struct{}, 1)
	c.AddEventHandler(func(raw any) {
		switch e := raw.(type) {
		case *events.OfflineSyncPreview:
			if l.offline != nil {
				l.offline.preview.Store(true)
			}
		case *events.OfflineSyncCompleted:
			if l.offline != nil {
				l.offline.complete()
			}
		case *events.Connected:
			select {
			case ready <- struct{}{}:
			default:
			}
		case *events.Disconnected, *events.LoggedOut, *events.ConnectFailure, *events.TemporaryBan, *events.PairError:
			cancel()
		case *events.Message:
			l.message(e)
		case *events.MediaRetry:
			l.stats.retries.Add(1)
		}
	})
	defer c.Disconnect()
	if !valid() || c.ConnectContext(ctx) != nil {
		return "connection-failed"
	}
	select {
	case <-ready:
	case <-ctx.Done():
		return "stopped"
	case <-time.After(45 * time.Second):
		return "connection-timeout"
	}
	if !valid() || !c.IsLoggedIn() {
		return "ownership-lost"
	}
	fmt.Fprintln(out, "secondary connected")
	if l.marks != nil {
		if l.offline == nil {
			fmt.Fprintln(console, "Send separately from the consenting test account to this account, 5 seconds apart:", l.codes)
		}
		return l.history(ctx, c, valid, out)
	}
	finish := time.NewTimer(14 * time.Minute)
	defer finish.Stop()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return "stopped"
		case <-ticker.C:
			l.stats.report(out)
		case <-finish.C:
			return "observed"
		}
	}
}
