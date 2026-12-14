package whatsmeow

import (
	"bytes"
	"compress/zlib"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/util/cbcutil"
	"google.golang.org/protobuf/proto"
)

func recentPage() *waHistorySync.HistorySync {
	chat := &waHistorySync.Conversation{ID: proto.String("123@s.whatsapp.net")}
	for _, id := range []string{"first", "second"} {
		chat.Messages = append(chat.Messages, &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
			Key:     &waCommon.MessageKey{RemoteJID: chat.ID, ID: proto.String(id)},
			Message: &waE2E.Message{Conversation: proto.String("fixture-" + id)},
		}})
	}
	return &waHistorySync.HistorySync{
		SyncType: waHistorySync.HistorySync_RECENT.Enum(), ChunkOrder: proto.Uint32(7),
		Conversations: []*waHistorySync.Conversation{chat},
	}
}

func compressedPage(t *testing.T, page *waHistorySync.HistorySync) []byte {
	t.Helper()
	raw, err := proto.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	writer := zlib.NewWriter(&buf)
	if _, err = writer.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Synthetic sender: match the history-specific media encryption in SDK Upload.
// Only the sender and the loopback server get the original bytes.
func historyMedia(t *testing.T, data []byte) (*waE2E.HistorySyncNotification, []byte) {
	t.Helper()
	key, body := fixtureMedia(t, data, MediaHistory)
	hash := sha256.Sum256(data)
	encHash := sha256.Sum256(body)
	return &waE2E.HistorySyncNotification{
		SyncType: waE2E.HistorySyncType_RECENT.Enum(), ChunkOrder: proto.Uint32(7),
		DirectPath: proto.String("/synthetic/history?fixture=1"), MediaKey: key,
		FileLength: proto.Uint64(uint64(len(data))), FileSHA256: hash[:], FileEncSHA256: encHash[:],
	}, body
}

func fixtureMedia(t *testing.T, data []byte, kind MediaType) ([]byte, []byte) {
	t.Helper()
	key := make([]byte, 32)
	rand.Read(key)
	iv, cipherKey, macKey, _ := getMediaKeys(key, kind)
	body, err := cbcutil.Encrypt(cipherKey, iv, data)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, macKey)
	mac.Write(iv)
	mac.Write(body)
	body = append(body, mac.Sum(nil)[:mediaHMACLength]...)
	return key, body
}

// Route only the synthetic SDK GET to this fixture's loopback port, without
// environment proxies or redirects. Bound the wire data before SDK io.ReadAll.
type historyLoopback struct{ port string }

func (l historyLoopback) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != "GET" || req.URL.Host != "history.invalid" || req.URL.Path != "/synthetic/history" {
		return nil, errEvidence
	}
	port, err := strconv.ParseUint(l.port, 10, 16)
	if err != nil || port == 0 {
		return nil, errEvidence
	}
	r := req.Clone(req.Context())
	r.URL.Scheme = "http"
	r.URL.Host = "127.0.0.1:" + l.port
	r.Host = r.URL.Host
	tr := &http.Transport{DisableKeepAlives: true, DisableCompression: true}
	resp, err := tr.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	// Returning an overflow as a RoundTrip error wraps it in url.Error,
	// which the SDK retries as a network failure. Fail the body read instead.
	resp.Body = http.MaxBytesReader(nil, resp.Body, pageLimit+16+mediaHMACLength)
	return resp, nil
}

func openPageProbe(t *testing.T, device string, bridge *pgx.Conn) pageProbe {
	t.Helper()
	c, b := openHistoryInbox(t, device, "one")
	c.mediaConnCache = &MediaConn{FetchedAt: time.Now(), TTL: 300, Hosts: []MediaConnHost{{Hostname: "history.invalid"}}}
	c.SetMediaHTTPClient(&http.Client{
		Transport:     historyLoopback{os.Getenv("BIFROST_PROBE_MEDIA_PORT")},
		Timeout:       3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	})
	return pageProbe{c, b, bridge}
}

func stageNotification(t *testing.T, n *waE2E.HistorySyncNotification) (device, bridge string, db *pgx.Conn) {
	t.Helper()
	ctx := t.Context()
	device, conn := historySchema(t)
	bridge, db = bridgeJournal(t)
	if _, err := db.Exec(ctx, pageDDL); err != nil {
		t.Fatal(err)
	}
	c, b := openHistoryInbox(t, device, "one")
	peer := attach(t, c)
	c.AddEventHandlerWithSuccessStatus(func(any) bool { return false })
	node := notificationStanza(t, c, "source", n)
	c.handleEncryptedMessage(ctx, &node)
	checkFirstReceipt(t, readFrame(t, peer), string(types.ReceiptTypePeerMsg), "source")
	requireQuiet(t, c, observe(t, peer))
	if err := b.handoff(ctx, openJournal(t, bridge), db, nil); err != nil {
		t.Fatal(err)
	}
	assertPending(t, conn, 0)
	return device, bridge, db
}

func TestInboxDownloadChild(t *testing.T) {
	fault := os.Getenv("BIFROST_PROBE_CRASH")
	if fault != "before_page" && fault != "after_page" {
		return
	}
	ctx := t.Context()
	dsn := os.Getenv("BIFROST_PROBE_JOURNAL")
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal("bridge connection")
	}
	defer db.Close(ctx)
	p := openPageProbe(t, os.Getenv("BIFROST_PROBE_DSN"), db)
	job, err := openJournal(t, dsn).Claim(ctx, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	var hook func()
	if fault == "before_page" {
		hook = func() { os.Exit(crashExit) }
	}
	if _, err = p.recoverPage(ctx, job, hook); err != nil {
		t.Fatal(err)
	}
	if fault == "after_page" {
		os.Exit(crashExit)
	}
	t.Fatal("missed page crash")
}

func serveHistory(t *testing.T, n *waE2E.HistorySyncNotification, respond func(http.ResponseWriter)) *atomic.Int32 {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/synthetic/history" ||
			q.Get("mms-type") != "md-msg-hist" || q.Get("hash") != base64.URLEncoding.EncodeToString(n.FileEncSHA256) {
			t.Error("unexpected media request")
			w.WriteHeader(400)
			return
		}
		respond(w)
	}))
	t.Cleanup(server.Close)
	t.Setenv("BIFROST_PROBE_MEDIA_PORT", strings.TrimPrefix(server.URL, "http://127.0.0.1:"))
	return &requests
}

func TestInboxDownloadRecovery(t *testing.T) {
	ctx := t.Context()
	want := recentPage()
	n, body := historyMedia(t, compressedPage(t, want))
	var expired atomic.Bool
	requests := serveHistory(t, n, func(w http.ResponseWriter) {
		if expired.Load() {
			w.WriteHeader(410)
			return
		}
		w.Write(body)
	})
	device, bridge, db := stageNotification(t, n)
	if requests.Load() != 0 {
		t.Fatal("unexpected automatic GET")
	}
	t.Setenv("BIFROST_PROBE_JOURNAL", bridge)
	journal := openJournal(t, bridge)
	for i, fault := range []string{"before_page", "after_page"} {
		crashProbe(t, "TestInboxDownloadChild", device, fault)
		var pages int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM probe_pages`).Scan(&pages); err != nil || pages != i || requests.Load() != int32(i+1) {
			t.Fatal(fault, pages, requests.Load(), err)
		}
		if _, err := db.Exec(ctx, `UPDATE jobs SET lease_until=clock_timestamp()-interval '1 second' WHERE state='running'`); err != nil {
			t.Fatal(err)
		}
		if count, err := journal.RecoverExpired(ctx); err != nil || count != 1 {
			t.Fatal("recover claim", count, err)
		}
	}
	expired.Store(true)
	job, err := journal.Claim(ctx, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	p := openPageProbe(t, device, db)
	got, err := p.recoverPage(ctx, job, nil)
	if err != nil || !proto.Equal(got, want) || requests.Load() != 2 {
		t.Fatal("page not recovered locally", err)
	}
	if err = journal.SetJobState(ctx, job, delivery.Done, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = journal.Claim(ctx, time.Minute); !errors.Is(err, delivery.ErrNoJob) {
		t.Fatal("unexpected successor", err)
	}
}

func TestInboxDownloadRefusal(t *testing.T) {
	for _, fault := range []string{
		"expired", "corrupt-media", "oversize-wire", "oversize-page", "wrong-chunk",
		"wrong-chat", "lost-claim", "retired-writer", "tampered-page",
	} {
		t.Run(fault, func(t *testing.T) {
			ctx := t.Context()
			page := recentPage()
			switch fault {
			case "oversize-page":
				page.Conversations[0].Messages[0].Message.Message.Conversation = proto.String(strings.Repeat("z", pageLimit+1))
			case "wrong-chunk":
				page.ChunkOrder = proto.Uint32(8)
			case "wrong-chat":
				page.Conversations[0].Messages[0].Message.Key.RemoteJID = proto.String("456@s.whatsapp.net")
			}
			n, body := historyMedia(t, compressedPage(t, page))
			device, bridge, db := stageNotification(t, n)
			journal := openJournal(t, bridge)
			job, err := journal.Claim(ctx, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			// Use a different connection so the download can't retain the tested lock.
			var change string
			target := bridge
			var want error
			switch fault {
			case "retired-writer":
				target = device
				change = `UPDATE history_writer SET epoch=epoch+1`
				want = errRetired
			case "lost-claim":
				change = `UPDATE jobs SET lease_until=clock_timestamp()-interval '1 second'`
				want = delivery.ErrClaimLost
			case "expired":
				want = ErrMediaDownloadFailedWith410
			case "corrupt-media":
				body[0] ^= 1
				want = ErrInvalidMediaEncSHA256
			default:
				want = errEvidence
			}
			requests := serveHistory(t, n, func(w http.ResponseWriter) {
				if change != "" {
					conn, err := pgx.Connect(ctx, target)
					if err != nil {
						t.Error("open competing connection")
						w.WriteHeader(400)
						return
					}
					defer conn.Close(ctx)
					if tag, err := conn.Exec(ctx, change); err != nil || tag.RowsAffected() != 1 {
						t.Error("missed ownership fault", err)
						w.WriteHeader(400)
						return
					}
				}
				switch fault {
				case "expired":
					w.WriteHeader(410)
				case "oversize-wire":
					w.Write(make([]byte, pageLimit+16+mediaHMACLength+1))
				default:
					w.Write(body)
				}
			})
			p := openPageProbe(t, device, db)
			got, err := p.recoverPage(ctx, job, nil)
			pages := 0
			if fault == "tampered-page" {
				if err != nil || !proto.Equal(got, page) {
					t.Fatal("initial page", err)
				}
				pages = 1
				if _, err = db.Exec(ctx, `UPDATE probe_pages SET sealed=set_byte(sealed,0,get_byte(sealed,0) # 1)`); err != nil {
					t.Fatal(err)
				}
				got, err = p.recoverPage(ctx, job, nil)
			}
			refused := errors.Is(err, want)
			if fault == "oversize-wire" {
				var overflow *http.MaxBytesError
				refused = errors.As(err, &overflow)
			}
			if !refused || got != nil || requests.Load() != 1 {
				t.Fatalf("refusal: error=%v requests=%d", err, requests.Load())
			}
			var retained bool
			if err = db.QueryRow(ctx, `SELECT state='running' AND payload=$1::jsonb
 AND (SELECT count(*) FROM probe_pages)=$2 FROM jobs WHERE id=$3`,
				job.Payload, pages, job.ID).Scan(&retained); err != nil || !retained {
				t.Fatal("lost source or committed invalid data", err)
			}
		})
	}
}
