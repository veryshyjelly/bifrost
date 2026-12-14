package main

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	hs "go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

const bound = 2 << 20
const pageSize = 50
const anchorDelay = 5 * time.Minute
const responseWindow = 3 * time.Minute
const sendTimeout = 20 * time.Second

type boundedTransport struct{}

func (boundedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != "GET" || r.URL.Scheme != "https" {
		return nil, fmt.Errorf("unexpected media operation")
	}
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil {
		resp.Body = http.MaxBytesReader(nil, resp.Body, bound+32)
	}
	return resp, err
}

type anchors [3]types.MessageInfo

func (a *anchors) add(m marker) bool {
	for j, prior := range a {
		if prior.ID == "" {
			if m.index != j {
				return false
			}
			a[j] = m.info
			return true
		}
		if prior.Chat != m.info.Chat || prior.ID == m.info.ID || !prior.Timestamp.Before(m.info.Timestamp) {
			return false
		}
	}
	return false
}

func matches(n *waE2E.HistorySyncNotification, id string) bool {
	return id != "" && n.GetSyncType() == waE2E.HistorySyncType_ON_DEMAND &&
		(n.OriginalMessageID != nil || n.PeerDataRequestSessionID != nil) &&
		(n.OriginalMessageID == nil || n.GetOriginalMessageID() == id) &&
		(n.PeerDataRequestSessionID == nil || n.GetPeerDataRequestSessionID() == id)
}

func (l *listener) history(ctx context.Context, c *whatsmeow.Client, valid func() bool, out io.Writer) string {
	a, status := l.collectMarkers(ctx, out)
	if status != "" {
		return status
	}
	anchor := a[2]
	alt, err := c.Store.GetAltJID(ctx, anchor.Chat)
	fmt.Fprintf(out, "lid=%t alternate_known=%t lookup_failed=%t\n", anchor.Chat.Server == types.HiddenUserServer, !alt.IsEmpty(), err != nil)
	return l.request(ctx, a, c, func() bool { return valid() && c.IsLoggedIn() }, out)
}

func (l *listener) collectMarkers(ctx context.Context, out io.Writer) (anchors, string) {
	var a anchors
	if l.offline != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
	}
	for i := range a {
		select {
		case <-ctx.Done():
			return a, "stopped-before-request"
		case m := <-l.marks:
			if !a.add(m) {
				return a, "marker-conflict"
			}
			fmt.Fprintln(out, "marker", i+1)
		}
	}
	if l.offline != nil {
		select {
		case <-ctx.Done():
			return a, "offline-sync-incomplete"
		case <-l.offline.done:
		}
	}
	return a, ""
}

type peer interface {
	BuildHistorySyncRequest(*types.MessageInfo, int) *waE2E.Message
	SendPeerMessage(context.Context, *waE2E.Message) (whatsmeow.SendResponse, error)
	Download(context.Context, whatsmeow.DownloadableMessage) ([]byte, error)
}

func (l *listener) request(ctx context.Context, a anchors, c peer, valid func() bool, out io.Writer) string {
	anchor := a[2]
	if l.delayed {
		// Reserve time for one send and the whole collection window. Do not
		// make a shortened observation look comparable to the immediate probe.
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= anchorDelay+sendTimeout+responseWindow {
			return "insufficient-session-time"
		}
		fmt.Fprintln(out, "waiting 5 minutes before the single request")
		timer := time.NewTimer(anchorDelay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return "stopped-before-request"
		case <-timer.C:
		}
	}
	if ctx.Err() != nil || !valid() || l.stats.overflow.Load() != 0 {
		return "preflight-failed"
	}
	l.active.Store(true)
	defer l.active.Store(false)
	send, stop := context.WithTimeout(ctx, sendTimeout)
	resp, err := c.SendPeerMessage(send, c.BuildHistorySyncRequest(&anchor, pageSize))
	stop()
	if err != nil || resp.ID == "" {
		return "unconfirmed-no-retry"
	}
	fmt.Fprintln(out, "request acknowledged; waiting up to 3 minutes")
	window, cancel := context.WithTimeout(ctx, responseWindow)
	defer cancel()
	var batch observation
	started := time.Now()
	matched := 0
	for {
		select {
		case <-window.Done():
			if ctx.Err() != nil {
				return "stopped-no-retry"
			}
			if !valid() || l.stats.overflow.Load() != 0 || len(l.pages) > 0 {
				return "unverified"
			}
			return batch.report(out)
		case n := <-l.pages:
			if window.Err() != nil || !valid() || l.stats.overflow.Load() != 0 {
				return "unverified"
			}
			correlated := matches(n, resp.ID)
			fmt.Fprintf(out, "elapsed_ms=%d correlated=%t\n", time.Since(started).Milliseconds(), correlated)
			if !correlated {
				continue
			}
			matched++
			if matched > maxReplies {
				return "reply-limit"
			}
			if status := batch.receive(window, c, n, a, l.codes, out); status != "" {
				return status
			}
		}
	}
}

const maxReplies = 8

// Retain only digests and aggregate comparisons between notifications.
type observation struct {
	chunks                                                   [maxReplies][32]byte
	seen                                                     [maxReplies]bool
	rows                                                     map[[32]byte][32]byte
	ids, texts, times, exact                                 [3]bool
	duplicates, overlap, older, recent, same, newer, undated int
}

func (b *observation) receive(ctx context.Context, c peer, n *waE2E.HistorySyncNotification, a anchors, codes [3]string, out io.Writer) string {
	if n.MessageAccessStatus != nil && !n.GetMessageAccessStatus().GetCompleteAccessGranted() {
		return "restricted"
	}
	data := n.InitialHistBootstrapInlinePayload
	if data == nil {
		if n.GetFileLength() == 0 || n.GetFileLength() > bound || len(n.MediaKey) != 32 || len(n.FileSHA256) != 32 || len(n.FileEncSHA256) != 32 || bytes.Equal(n.FileSHA256, n.FileEncSHA256) {
			return "invalid-media-evidence"
		}
		var err error
		data, err = c.Download(ctx, n)
		hash := sha256.Sum256(data)
		if err != nil || uint64(len(data)) != n.GetFileLength() || !bytes.Equal(hash[:], n.FileSHA256) {
			return "download-failed"
		}
	}
	if ctx.Err() != nil {
		return "download-timeout"
	}
	return b.add(n, data, a, codes, out)
}

func (b *observation) add(n *waE2E.HistorySyncNotification, data []byte, a anchors, codes [3]string, out io.Writer) string {
	if len(data) > bound {
		return "too-large"
	}
	src := bytes.NewReader(data)
	z, err := zlib.NewReader(src)
	if err != nil {
		return "invalid-compression"
	}
	defer z.Close()
	raw, err := io.ReadAll(io.LimitReader(z, bound+1))
	if err != nil || len(raw) > bound || src.Len() != 0 {
		return "invalid-size"
	}
	var p hs.HistorySync
	if proto.Unmarshal(raw, &p) != nil || p.GetSyncType() != hs.HistorySync_ON_DEMAND || p.ChunkOrder == nil || (n.ChunkOrder != nil && p.GetChunkOrder() != n.GetChunkOrder()) || len(p.Conversations) != 1 {
		return "invalid-page"
	}
	chat := p.Conversations[0]
	if chat.GetID() != a[2].Chat.String() || len(chat.Messages) > pageSize+1 {
		return "unexpected-conversation"
	}
	index := p.GetChunkOrder()
	if index >= maxReplies {
		return "invalid-chunk"
	}
	digest := sha256.Sum256(raw)
	if b.seen[index] {
		if b.chunks[index] != digest {
			return "chunk-conflict"
		}
		b.duplicates++
		fmt.Fprintf(out, "duplicate_chunk=%d\n", index)
		return ""
	}
	b.seen[index] = true
	b.chunks[index] = digest
	if b.rows == nil {
		b.rows = make(map[[32]byte][32]byte)
	}
	for _, row := range chat.Messages {
		m := row.GetMessage()
		k := m.GetKey()
		if k.GetID() == "" || k.GetRemoteJID() != "" && k.GetRemoteJID() != chat.GetID() {
			return "invalid-row"
		}
		wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
		if err != nil {
			return "invalid-row"
		}
		rowHash := sha256.Sum256(wire)
		keyHash := sha256.Sum256([]byte(k.GetID()))
		if previous, exists := b.rows[keyHash]; exists {
			if previous != rowHash {
				return "row-conflict"
			}
			b.overlap++
			continue
		}
		if len(b.rows) >= pageSize+1 {
			return "row-limit"
		}
		b.rows[keyHash] = rowHash
		ts := int64(m.GetMessageTimestamp())
		switch {
		case ts <= 0:
			b.undated++
		case ts < a[0].Timestamp.Unix():
			b.older++
		case ts < a[2].Timestamp.Unix():
			b.recent++
		case ts == a[2].Timestamp.Unix():
			b.same++
		default:
			b.newer++
		}
		for j, anchor := range a {
			id := k.GetID() == anchor.ID
			body := text(m.GetMessage()) == codes[j]
			stamp := int64(m.GetMessageTimestamp()) == anchor.Timestamp.Unix()
			b.ids[j] = b.ids[j] || id
			b.texts[j] = b.texts[j] || body
			b.times[j] = b.times[j] || stamp
			b.exact[j] = b.exact[j] || (id && body && stamp && k.FromMe != nil && !k.GetFromMe())
		}
	}
	fmt.Fprintf(out, "chunk=%d rows=%d progress=%d end_present=%t end=%t terminal_present=%t terminal=%d\n", index, len(chat.Messages), p.GetProgress(), chat.EndOfHistoryTransfer != nil, chat.GetEndOfHistoryTransfer(), chat.EndOfHistoryTransferType != nil, chat.GetEndOfHistoryTransferType())
	return ""
}

// No terminal enum or progress value proves completeness. Report only
// whether both controlled predecessors appeared in contiguous chunks.
func (b *observation) report(out io.Writer) string {
	last := -1
	gaps := 0
	for i, seen := range b.seen {
		if seen {
			gaps += i - last - 1
			last = i
		}
	}
	if last < 0 {
		return "timeout-incomplete"
	}
	fmt.Fprintf(out, "unique_rows=%d duplicate_chunks=%d overlap=%d gaps=%d before_first=%d marker_window=%d anchor_second=%d newer=%d undated=%d\n", len(b.rows), b.duplicates, b.overlap, gaps, b.older, b.recent, b.same, b.newer, b.undated)
	fmt.Fprintf(out, "ids=%v texts=%v times=%v exact=%v\n", b.ids, b.texts, b.times, b.exact)
	if gaps != 0 {
		return "chunk-gap"
	}
	if !b.exact[0] || !b.exact[1] {
		return "predecessors-unverified"
	}
	return "page-inspected"
}
