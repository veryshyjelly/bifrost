package whatsmeow

import (
	"context"
	"errors"
	"testing"
	"time"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

type fakeTransport struct {
	Transport
	Targets
	attempts int
	result   string
}

func (*fakeTransport) IsConnected() bool { return true }
func (*fakeTransport) IsLoggedIn() bool  { return true }
func (f *fakeTransport) SendMessage(ctx context.Context, to types.JID, m *waE2E.Message, extra ...wm.SendRequestExtra) (wm.SendResponse, error) {
	f.attempts++
	r := wm.SendResponse{ID: extra[0].ID, Timestamp: time.Now()}
	if to.String() != "12025550123@s.whatsapp.net" || m.GetExtendedTextMessage().GetText() != "hello" {
		return r, delivery.ErrInvalid
	}
	switch f.result {
	case "refused":
		return r, wm.ErrServerReturnedError
	case "lost":
		return r, context.DeadlineExceeded
	case "wrong":
		r.ID = "wrong"
	case "missing":
		r.Timestamp = time.Time{}
	}
	return r, nil
}
func TestUncertainRetiresSender(t *testing.T) {
	for _, mode := range []string{"lost", "wrong", "missing", "refused", "ok"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f := &fakeTransport{result: mode}
			s, err := NewSender(ctx, "session", func() error { return nil }, f, f)
			if err != nil {
				t.Fatal(err)
			}
			req := sdk.SendTextRequest{ChatID: "12025550123@c.us", Text: "hello"}
			send := func(key string) (*sdk.MessageResponse, error) { return s.SendText(t.Context(), "session", req, key) }
			result, err := send("first")
			switch mode {
			case "ok":
				if err != nil || result.MessageID != stanza("session", "first") {
					t.Fatal(result, err)
				}
			case "refused":
				var outcome delivery.Outcome
				if !errors.As(err, &outcome) {
					t.Fatal(err)
				}
				if retry, unknown, _ := outcome.DeliveryOutcome(); retry || unknown {
					t.Fatal("refusal classified as ambiguous")
				}
			default:
				if !errors.Is(err, delivery.ErrUncertain) || result != nil {
					t.Fatal(err)
				}
				if _, err := send("second"); err != delivery.ErrLocalRetry || f.attempts != 1 {
					t.Fatal("ambiguous client reused")
				}
			}
			cancel()
			if _, err := send("third"); err != delivery.ErrLocalRetry || f.attempts != 1 {
				t.Fatal("stale client reused")
			}
		})
	}
}
