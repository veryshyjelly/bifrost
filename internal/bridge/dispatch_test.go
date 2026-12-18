package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"

	"github.com/go-telegram/bot/models"
	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/relay"
)

// These unexpected capabilities panic through the embedded nil interface. A
// command/media/owner guard must decide its path before touching source state.
type noSource struct{ SourceStore }
type noWhatsApp struct{ WhatsApp }

func TestCompleteIncomingExtensionReceivesTextAndMediaAfterEnvelopeChecks(t *testing.T) {
	text := &recordedText{}
	count := 0
	d, err := New(noSource{}, text, noWhatsApp{}, Options{AccountID: "account", SessionID: "session", OwnerID: 123, Extensions: Extensions{Incoming: func(_ context.Context, j delivery.Job, _ *delivery.Effects) error { count++; return nil }}})
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"chat", "image"} {
		payload, _ := json.Marshal(map[string]any{"event": "message.received", "accountId": "account", "sessionId": "session", "idempotencyKey": "fixture", "data": map[string]any{"id": "fixture", "chatId": "peer@g.us", "type": kind}})
		j := delivery.Job{Event: delivery.Event{AccountID: "account", Kind: "wa", Dedup: "ow:fixture", Payload: payload}}
		if err := d.Handlers()["wa"](t.Context(), j, nil); err != nil {
			t.Fatal(err)
		}
		j.AccountID = "foreign"
		if err := d.Handlers()["wa"](t.Context(), j, nil); !errors.Is(err, delivery.ErrInvalid) {
			t.Fatal(err)
		}
	}
	if count != 2 || text.incoming != 0 {
		t.Fatal(count, text.incoming)
	}
}

type recordedText struct{ incoming, outgoing, read int }

func (r *recordedText) IncomingText(context.Context, delivery.Job, *delivery.Effects, relay.Incoming) error {
	r.incoming++
	return nil
}
func (r *recordedText) OutgoingText(context.Context, delivery.Job, *delivery.Effects, relay.Outgoing) error {
	r.outgoing++
	return nil
}
func (r *recordedText) MarkRead(context.Context, delivery.Job, *delivery.Effects) error {
	r.read++
	return nil
}

func telegramJob(raw string) delivery.Job {
	var u models.Update
	_ = json.Unmarshal([]byte(raw), &u)
	payload, _ := json.Marshal(map[string]any{"bot": "master", "update": json.RawMessage(raw)})
	return delivery.Job{Event: delivery.Event{AccountID: "account", Kind: "tg", Dedup: "tg:master:" + strconv.FormatInt(u.ID, 10), Payload: payload}}
}
func TestDispatcherRetainsCommandsEditsAndMixedMediaForDedicatedHandlers(t *testing.T) {
	text := &recordedText{}
	other := 0
	d, err := New(noSource{}, text, noWhatsApp{}, Options{AccountID: "account", SessionID: "session", OwnerID: 123, Extensions: Extensions{Telegram: func(_ context.Context, _ delivery.Job, _ *delivery.Effects, bot string, u *models.Update) error {
		if bot != "master" || u.ID != 1 {
			t.Error("native update lost")
		}
		other++
		return nil
	}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"update_id":1,"message":{"message_id":1,"from":{"id":123},"chat":{"id":-200,"type":"supergroup"},"text":"/mention"}}`,
		`{"update_id":1,"edited_message":{"message_id":1,"from":{"id":123},"chat":{"id":-200,"type":"supergroup"},"text":"edited"}}`,
		`{"update_id":1,"message":{"message_id":1,"from":{"id":123},"chat":{"id":-200,"type":"supergroup"},"text":"partial","photo":[{"file_id":"fixture"}]}}`,
	} {
		if err := d.Handlers()["tg"](t.Context(), telegramJob(raw), nil); err != nil {
			t.Fatal(err)
		}
	}
	if other != 3 || text.outgoing != 0 {
		t.Fatal("unsupported content was partially forwarded", other, text.outgoing)
	}
	d.c.Extensions.Telegram = nil
	job := telegramJob(`{"update_id":1,"message":{"message_id":1,"from":{"id":123},"chat":{"id":-200,"type":"supergroup"},"text":"/history"}}`)
	if err := d.Handlers()["tg"](t.Context(), job, nil); !errors.Is(err, delivery.ErrUnsupported) {
		t.Fatal("missing command handler was silently acknowledged", err)
	}
}
func TestDispatcherRechecksNativeOwnerAndExactActorKeys(t *testing.T) {
	text := &recordedText{}
	other := 0
	d, err := New(noSource{}, text, noWhatsApp{}, Options{AccountID: "account", SessionID: "session", OwnerID: 123, Extensions: Extensions{Telegram: func(context.Context, delivery.Job, *delivery.Effects, string, *models.Update) error {
		other++
		return nil
	}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"update_id":1,"message":{"message_id":1,"from":{"id":456},"chat":{"id":-200},"text":"hello"}}`,
		`{"update_id":1,"message":{"message_id":1,"from":{"ID":123},"chat":{"id":-200},"text":"hello"}}`,
		`{"update_id":1,"callback_query":{"id":"fixture","from":{"id":456},"data":"owner-control"}}`,
		`{"update_id":1,"message":{"message_id":1,"from":{"id":123,"is_bot":true},"chat":{"id":-200},"text":"hello"}}`,
	} {
		if err := d.Handlers()["tg"](t.Context(), telegramJob(raw), nil); err != nil {
			t.Fatal(err)
		}
	}
	if other != 0 || text.outgoing != 0 {
		t.Fatal("unauthorized update reached a handler")
	}
}
func TestWhatsAppMediaCannotReachTextRelayOrLoseItsOriginalEnvelope(t *testing.T) {
	text := &recordedText{}
	other := 0
	d, err := New(noSource{}, text, noWhatsApp{}, Options{AccountID: "account", SessionID: "session", OwnerID: 123, Extensions: Extensions{WhatsApp: map[sdk.WebhookEvent]delivery.Handler{sdk.EventMessageReceived: func(_ context.Context, j delivery.Job, _ *delivery.Effects) error {
		other++
		if !json.Valid(j.Payload) {
			t.Error("original envelope lost")
		}
		return nil
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	job := delivery.Job{Event: delivery.Event{AccountID: "account", Kind: "wa", Dedup: "ow:fixture", Payload: []byte(`{"event":"message.received","sessionId":"session","accountId":"account","idempotencyKey":"fixture","data":{"id":"fixture","chatId":"123@g.us","type":"image","body":"caption"}}`)}}
	if err := d.Handlers()["wa"](t.Context(), job, nil); err != nil {
		t.Fatal(err)
	}
	if other != 1 || text.incoming != 0 {
		t.Fatal("caption was relayed without its media")
	}
	job.Payload = []byte(`{"event":"message.received","sessionId":"foreign","accountId":"account","idempotencyKey":"fixture","data":{"type":"image"}}`)
	if err := d.Handlers()["wa"](t.Context(), job, nil); !errors.Is(err, delivery.ErrInvalid) || other != 1 {
		t.Fatal("foreign session reached a handler", err)
	}
}

func TestPassiveMembershipAfterOwnerChecks(t *testing.T) {
	text := &recordedText{}
	d, err := New(noSource{}, text, noWhatsApp{}, Options{AccountID: "account", SessionID: "session", OwnerID: 123})
	if err != nil {
		t.Fatal(err)
	}
	dispatch := d.Handlers()["tg"]
	const event = `"my_chat_member":{"from":{"id":123},"chat":{"id":-1,"type":"group"},"old_chat_member":{"status":"member"},"new_chat_member":{"status":"left"}}`
	const message = `"message":{"message_id":1,"from":{"id":123},"chat":{"id":-1,"type":"supergroup"},`
	const join = `"new_chat_member":{"id":42},"new_chat_participant":{"id":42},"new_chat_members":[{"id":42}]`
	const leave = `"left_chat_member":{"id":42},"left_chat_participant":{"id":42}`
	for _, part := range []string{event, message + join + "}", message + leave + "}"} {
		j := telegramJob(`{"update_id":1,` + part + `}`)
		for range 2 {
			if err := dispatch(t.Context(), j, nil); err != nil {
				t.Fatal(err)
			}
		}
		j.AccountID = "foreign"
		if err := dispatch(t.Context(), j, nil); err != delivery.ErrInvalid {
			t.Fatal(err)
		}
	}
	for _, part := range []string{event + `,"unknown":{}`, message + join + `,"text":"/status"}`, message + leave + `,"photo":[{"file_id":"x"}]}`, message + join + `,` + leave + `}`, message + join + `,"unknown":{}}`} {
		if err := dispatch(t.Context(), telegramJob(`{"update_id":1,`+part+`}`), nil); err != delivery.ErrUnsupported {
			t.Fatal("mixed update swallowed", part, err)
		}
	}
	if text.outgoing != 0 {
		t.Fatal("relayed membership")
	}
}
