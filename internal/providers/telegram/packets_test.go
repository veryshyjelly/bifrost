package telegram

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"
	"github.com/veryshyjelly/bifrost/internal/attachments"
	"github.com/veryshyjelly/bifrost/internal/control"
	"github.com/veryshyjelly/bifrost/internal/presentation"
	"github.com/veryshyjelly/bifrost/internal/providers"
	"github.com/veryshyjelly/bifrost/internal/relay"
)

func TestTextPacketOptionalMarkupOnWire(t *testing.T) {
	for _, tc := range []struct {
		name   string
		markup *models.InlineKeyboardMarkup
		want   string
	}{
		{name: "absent"},
		{name: "empty", markup: &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{}}, want: `{"inline_keyboard":[]}`},
		{name: "choice", markup: &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{{{Text: "Keep", CallbackData: "rev-keep:fixture"}}}}, want: `{"inline_keyboard":[[{"text":"Keep","callback_data":"rev-keep:fixture"}]]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					t.Error(err)
				}
				if got := r.FormValue("reply_markup"); got != tc.want {
					t.Errorf("reply_markup = %q, want %q", got, tc.want)
				}
				if tc.markup == nil && r.MultipartForm.Value["reply_markup"] != nil {
					t.Error("absent markup must be omitted")
				}
				if r.FormValue("message_thread_id") != "540" || r.FormValue("text") != "fixture" {
					t.Error("packet destination or text changed")
				}
				fmt.Fprint(w, `{"ok":true,"result":{"message_id":101,"date":1700000000,"chat":{"id":-100,"type":"supergroup"}}}`)
			}))
			defer server.Close()
			client, err := New(server.URL, "fixture", nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.SendPacket(t.Context(), relay.NativePacket{Kind: "text", Target: control.Target{BotID: "master", ChatID: -100, ThreadID: 540}, Body: presentation.Value{Text: "fixture"}, Markup: tc.markup}, nil)
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRestrictedCaptionRequiresMatchingTelegramSend(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
		}
		if r.FormValue("caption") != "@Alice" || !strings.Contains(r.FormValue("caption_entities"), `"text_mention"`) || !strings.Contains(r.FormValue("reply_parameters"), `"message_id":9`) {
			t.Error("missing caption, entity or reply")
		}
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request: BOT_ACCESS_RESTRICTED"}`)
	}))
	defer server.Close()
	c, err := New(server.URL, "fixture", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"photo", "video", "animation", "audio", "voice", "document"} {
		t.Run(kind, func(t *testing.T) {
			p := relay.NativePacket{Kind: kind, Target: control.Target{BotID: "201", ChatID: -100, ThreadID: 44}, ReplyTo: 9, Asset: &attachments.Asset{Name: "fixture.bin"},
				Body: presentation.Value{Text: "@Alice", Entities: []models.MessageEntity{{Type: models.MessageEntityTypeTextMention, Length: 6, User: &models.User{ID: 200, IsBot: true, Username: "alice_bot"}}}},
			}
			_, err := c.SendPacket(t.Context(), p, strings.NewReader("fixture"))
			var refusal *providers.Error
			if !errors.As(err, &refusal) || !p.MatchesMentionRefusal(refusal) {
				t.Fatal("unrecognized refusal", err)
			}
			for _, wrong := range []string{"", "sendMessage", "getChatMember", "sendSticker"} {
				refusal.Operation = wrong
				if p.MatchesMentionRefusal(refusal) {
					t.Fatal("accepted unrelated operation", wrong)
				}
			}
		})
	}
}
