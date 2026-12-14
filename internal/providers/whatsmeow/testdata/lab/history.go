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
	var a anchors
	for i := range a {
		select {
		case <-ctx.Done():
			return "stopped-before-request"
		case m := <-l.marks:
			if !a.add(m) {
				return "marker-conflict"
			}
			fmt.Fprintln(out, "marker", i+1)
		}
	}
	anchor := a[2]
	alt, err := c.Store.GetAltJID(ctx, anchor.Chat)
	fmt.Fprintf(out, "lid=%t alternate_known=%t lookup_failed=%t\n", anchor.Chat.Server == types.HiddenUserServer, !alt.IsEmpty(), err != nil)
	return l.request(ctx, a, c, func() bool { return valid() && c.IsLoggedIn() }, out)
}

type peer interface {
	BuildHistorySyncRequest(*types.MessageInfo, int) *waE2E.Message
	SendPeerMessage(context.Context, *waE2E.Message) (whatsmeow.SendResponse, error)
	Download(context.Context, whatsmeow.DownloadableMessage) ([]byte, error)
}

func (l *listener) request(ctx context.Context, a anchors, c peer, valid func() bool, out io.Writer) string {
	anchor := a[2]
	if ctx.Err() != nil || !valid() || l.stats.overflow.Load() != 0 {
		return "preflight-failed"
	}
	l.active.Store(true)
	defer l.active.Store(false)
	send, stop := context.WithTimeout(ctx, 20*time.Second)
	resp, err := c.SendPeerMessage(send, c.BuildHistorySyncRequest(&anchor, pageSize))
	stop()
	if err != nil || resp.ID == "" {
		return "unconfirmed-no-retry"
	}
	fmt.Fprintln(out, "request acknowledged; waiting up to 3 minutes")
	wait := time.NewTimer(3 * time.Minute)
	defer wait.Stop()
	for {
		select {
		case <-ctx.Done():
			return "stopped-no-retry"
		case <-wait.C:
			return "timeout-incomplete"
		case n := <-l.pages:
			if !matches(n, resp.ID) {
				fmt.Fprintln(out, "unmatched notification")
				continue
			}
			if !valid() || l.stats.overflow.Load() != 0 {
				return "unverified"
			}
			if n.MessageAccessStatus != nil && !n.GetMessageAccessStatus().GetCompleteAccessGranted() {
				return "restricted"
			}
			data := n.InitialHistBootstrapInlinePayload
			if data == nil {
				if n.GetFileLength() == 0 || n.GetFileLength() > bound || len(n.MediaKey) != 32 || len(n.FileSHA256) != 32 || len(n.FileEncSHA256) != 32 || bytes.Equal(n.FileSHA256, n.FileEncSHA256) {
					return "invalid-media-evidence"
				}
				data, err = c.Download(ctx, n)
				hash := sha256.Sum256(data)
				if err != nil || uint64(len(data)) != n.GetFileLength() || !bytes.Equal(hash[:], n.FileSHA256) {
					return "download-failed"
				}
			}
			return inspect(n, data, a, l.codes, out)
		}
	}
}

// Only report comparisons. A single page never proves completeness.
func inspect(n *waE2E.HistorySyncNotification, data []byte, a anchors, codes [3]string, out io.Writer) string {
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
	var ids, texts, times, exact [3]bool
	for _, row := range chat.Messages {
		m := row.GetMessage()
		k := m.GetKey()
		if k.GetID() == "" || k.GetRemoteJID() != "" && k.GetRemoteJID() != chat.GetID() {
			return "invalid-row"
		}
		for j, anchor := range a {
			id := k.GetID() == anchor.ID
			body := text(m.GetMessage()) == codes[j]
			stamp := int64(m.GetMessageTimestamp()) == anchor.Timestamp.Unix()
			ids[j] = ids[j] || id
			texts[j] = texts[j] || body
			times[j] = times[j] || stamp
			exact[j] = exact[j] || (id && body && stamp && k.FromMe != nil && !k.GetFromMe())
		}
	}
	fmt.Fprintf(out, "chunk=%d rows=%d progress=%d end_present=%t end=%t terminal_present=%t terminal=%d ids=%v texts=%v times=%v exact=%v\n", p.GetChunkOrder(), len(chat.Messages), p.GetProgress(), chat.EndOfHistoryTransfer != nil, chat.GetEndOfHistoryTransfer(), chat.EndOfHistoryTransferType != nil, chat.GetEndOfHistoryTransferType(), ids, texts, times, exact)
	if !exact[0] || !exact[1] {
		return "predecessors-unverified"
	}
	return "page-inspected"
}
