// The SDK probe drives the same bounded collector as the candidate. Keep
// the reference-only ordering projection and SDK client inside the fixture.
package whatsmeow

import (
	"context"
	"errors"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/history"
	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow/demand"
	"go.mau.fi/whatsmeow/proto/waE2E"
	hs "go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
)

type demandScope = demand.Scope

var errIncomplete = demand.ErrIncomplete
var validDemandMessage = demand.ValidMessage

type demandWindow struct {
	*demand.Window
	scope demandScope
	count int
}

func newDemand(s demandScope, count int, head *waWeb.WebMessageInfo) (*demandWindow, error) {
	w, err := demand.New(s, count, head, nil)
	if err != nil {
		return nil, errEvidence
	}
	return &demandWindow{w, s, count}, nil
}
func (w *demandWindow) accept(ctx context.Context, s demandScope, n *waE2E.HistorySyncNotification, p *hs.HistorySync) error {
	err := w.Accept(ctx, s, n, p)
	if errors.Is(err, demand.ErrEvidence) {
		return errEvidence
	}
	return err
}
func (w *demandWindow) ordered(ctx context.Context) ([]sdk.ChatHistoryMessage, error) {
	rows, err := w.Rows(ctx)
	if err != nil {
		return nil, err
	}
	return orderFixtureMessages(w.scope, rows), nil
}

func orderFixtureMessages(scope demandScope, messages map[string]*waWeb.WebMessageInfo) []sdk.ChatHistoryMessage {
	rows := make([]sdk.ChatHistoryMessage, 0, len(messages))
	for id, m := range messages {
		row := sdk.ChatHistoryMessage{ID: id, ChatID: scope.Chat.String(), Timestamp: int64(m.GetMessageTimestamp()), FromMe: m.Key.GetFromMe()}
		if parent := m.Message.GetExtendedTextMessage().GetContextInfo().GetStanzaID(); parent != "" {
			row.QuotedMessage = &sdk.QuotedMessage{ID: parent}
		}
		rows = append(rows, row)
	}
	return history.Ordered(rows)
}
