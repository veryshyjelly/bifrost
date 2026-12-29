package relay

import (
	"context"
	"strings"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/providers"
)

var mentionOperations = map[string]string{
	"text": "sendMessage", "photo": "sendPhoto", "video": "sendVideo", "animation": "sendAnimation",
	"audio": "sendAudio", "voice": "sendVoice", "document": "sendDocument",
}

// MatchesMentionRefusal requires a definitive refusal for the exact SDK send,
// not an unrelated membership lookup, media method or ambiguous response.
func (p NativePacket) MatchesMentionRefusal(refusal *providers.Error) bool {
	return refusal != nil && refusal.Service == "telegram" && refusal.Status == 400 &&
		!refusal.Retry && !refusal.Uncertain && refusal.Reason == "bot_access_restricted" &&
		refusal.Operation != "" && refusal.Operation == mentionOperations[p.Kind]
}

// BotMentionLinkFallback operates on a single frozen request, not its plan.
// It preserves the selected upload, text, ranges and all other entities.
// Its caller must verify the saved username still belongs to the saved ID.
func BotMentionLinkFallback(packet NativePacket) (NativePacket, bool) {
	if mentionOperations[packet.Kind] == "" || packet.Fallback != nil || packet.MentionFallback != nil {
		return NativePacket{}, false
	}
	fallback := packet
	fallback.UseFallback, fallback.FallbackLabel = false, nil
	fallback.Body.Entities = append([]models.MessageEntity(nil), packet.Body.Entities...)
	changed := false
	for i, entity := range fallback.Body.Entities {
		u := entity.User
		if entity.Type != models.MessageEntityTypeTextMention || u == nil || !u.IsBot {
			continue
		}
		if u.ID <= 0 || u.Username == "" || len(u.Username) > 64 {
			return NativePacket{}, false
		}
		for _, c := range u.Username {
			if c != '_' && !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') && !(c >= '0' && c <= '9') {
				return NativePacket{}, false
			}
		}
		entity.Type, entity.URL, entity.User = models.MessageEntityTypeTextLink, "https://t.me/"+u.Username, nil
		fallback.Body.Entities[i] = entity
		changed = true
	}
	return fallback, changed
}

// NativeMentionRefusal binds verification to the exact selected request that
// Telegram refused, including any original-document or label suffix.
type NativeMentionRefusal struct {
	Part            int
	Role, EffectKey string
	Packet          NativePacket
}

type nativeMentionFallbackStore interface {
	PrepareNativeMentionFallback(context.Context, delivery.Job, string, NativeMentionRefusal) (NativePlan, error)
}
type nativeMentionMembership interface {
	ChatMember(context.Context, *bot.GetChatMemberParams) (*models.ChatMember, error)
}

func nativeMentionUser(m *models.ChatMember) *models.User {
	if m == nil {
		return nil
	}
	switch m.Type {
	case models.ChatMemberTypeOwner:
		if m.Owner != nil {
			return m.Owner.User
		}
	case models.ChatMemberTypeAdministrator:
		if m.Administrator != nil {
			return &m.Administrator.User
		}
	case models.ChatMemberTypeMember:
		if m.Member != nil {
			return m.Member.User
		}
	case models.ChatMemberTypeRestricted:
		if m.Restricted != nil {
			return m.Restricted.User
		}
	case models.ChatMemberTypeLeft:
		if m.Left != nil {
			return m.Left.User
		}
	case models.ChatMemberTypeBanned:
		if m.Banned != nil {
			return m.Banned.User
		}
	}
	return nil
}

func (n *Native) mentionFallback(ctx context.Context, j delivery.Job, e *delivery.Effects, p NativePlan, refused NativeMentionRefusal) (NativePlan, bool, error) {
	store, ok := n.store.(nativeMentionFallbackStore)
	if !ok {
		return p, false, nil
	}
	packet := refused.Packet
	if _, ok := BotMentionLinkFallback(packet); !ok {
		return p, false, nil
	}
	client, err := n.clients(ctx, j.AccountID, "master")
	if err != nil {
		return p, false, local(err)
	}
	reader, ok := client.(nativeMentionMembership)
	if !ok {
		return p, false, delivery.ErrUnsupported
	}
	seen := map[int64]string{}
	for _, entity := range packet.Body.Entities {
		u := entity.User
		if entity.Type != models.MessageEntityTypeTextMention || u == nil || !u.IsBot {
			continue
		}
		if prior, ok := seen[u.ID]; ok {
			if !strings.EqualFold(prior, u.Username) {
				return p, false, delivery.ErrInvalid
			}
			continue
		}
		seen[u.ID] = u.Username
		if err := e.Permit(); err != nil {
			return p, false, err
		}
		member, err := reader.ChatMember(ctx, &bot.GetChatMemberParams{ChatID: packet.Target.ChatID, UserID: u.ID})
		if err != nil {
			return p, false, err
		}
		current := nativeMentionUser(member)
		if current == nil || !current.IsBot || current.ID != u.ID || !strings.EqualFold(current.Username, u.Username) {
			return p, false, delivery.ErrInvalid
		}
	}
	prepared, err := store.PrepareNativeMentionFallback(ctx, j, p.Key, refused)
	return prepared, err == nil, local(err)
}
