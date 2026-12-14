package whatsmeow

import (
	"context"
	"errors"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/providers"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

type interactionTargets interface {
	NativeInteraction(context.Context, string, string) (identity.NativeInteraction, error)
}
type interactionClient interface {
	GenerateMessageID() types.MessageID
	BuildReaction(types.JID, types.JID, types.MessageID, string) *waE2E.Message
	BuildRevoke(types.JID, types.JID, types.MessageID) *waE2E.Message
	BuildEdit(types.JID, types.MessageID, *waE2E.Message) *waE2E.Message
	BuildPollVote(context.Context, *types.MessageInfo, []string) (*waE2E.Message, error)
}

var _ interactionClient = (*wm.Client)(nil)

type buildInteraction func(context.Context, interactionClient, types.MessageInfo) (*waE2E.Message, *waCommon.MessageKey, error)

// Compare the generated protocol key to the independently bound evidence.
// In particular, never accept an SDK inference of FromMe from matching user
// digits in different JID namespaces.
func matchesInteraction(k *waCommon.MessageKey, i types.MessageInfo) bool {
	if k == nil || k.FromMe == nil || k.GetFromMe() != i.IsFromMe || k.GetID() != i.ID || k.GetRemoteJID() != i.Chat.String() {
		return false
	}
	if !i.IsGroup {
		return k.GetParticipant() == ""
	}
	return k.GetParticipant() == i.Sender.String() || i.IsFromMe && k.GetParticipant() == ""
}
func (s *Sender) interact(ctx context.Context, session, chat, id string, build buildInteraction) (*sdk.MessageResponse, error) {
	if session != s.session || id == "" {
		return nil, delivery.ErrInvalid
	}
	client, ok := s.client.(interactionClient)
	if !ok {
		return nil, delivery.ErrUnsupported
	}
	targets, ok := s.targets.(interactionTargets)
	if !ok {
		return nil, delivery.ErrUnsupported
	}
	to, err := destination(chat, true)
	if err != nil {
		return nil, err
	}
	target, err := targets.NativeInteraction(ctx, chat, id)
	if err != nil {
		return nil, err
	}
	author, err := destination(target.Sender, false)
	if err != nil || target.Stanza == "" {
		return nil, delivery.ErrIncomplete
	}
	i := types.MessageInfo{ID: target.Stanza, MessageSource: types.MessageSource{Chat: to, Sender: author, IsGroup: to.Server == types.GroupServer, IsFromMe: target.Own}}
	var result *sdk.MessageResponse
	err = s.withTransport(ctx, session, func(call context.Context) error {
		msg, key, err := build(call, client, i)
		if err != nil {
			return err
		}
		if msg == nil || !matchesInteraction(key, i) {
			return errors.Join(delivery.ErrInvalid, identity.ErrConflict)
		}
		outer := client.GenerateMessageID()
		if outer == "" || outer == i.ID {
			return delivery.ErrInvalid
		}
		result, err = s.writePacket(call, to, msg, outer)
		return err
	})
	return result, err
}
func (s *Sender) React(ctx context.Context, session string, p sdk.ReactMessageRequest) error {
	_, err := s.interact(ctx, session, p.ChatID, p.MessageID, func(_ context.Context, c interactionClient, i types.MessageInfo) (*waE2E.Message, *waCommon.MessageKey, error) {
		m := c.BuildReaction(i.Chat, i.Sender, i.ID, p.Emoji)
		return m, m.GetReactionMessage().GetKey(), nil
	})
	return err
}
func (s *Sender) DeleteMessage(ctx context.Context, session string, p sdk.DeleteMessageRequest) error {
	if p.ForEveryone == nil || !*p.ForEveryone {
		return delivery.ErrInvalid
	}
	_, err := s.interact(ctx, session, p.ChatID, p.MessageID, func(_ context.Context, c interactionClient, i types.MessageInfo) (*waE2E.Message, *waCommon.MessageKey, error) {
		if !i.IsFromMe && !i.IsGroup {
			return nil, nil, delivery.ErrUnsupported
		}
		m := c.BuildRevoke(i.Chat, i.Sender, i.ID)
		return m, m.GetProtocolMessage().GetKey(), nil
	})
	return err
}
func (s *Sender) Edit(ctx context.Context, session string, p sdk.EditMessageRequest) (*sdk.MessageResponse, error) {
	if p.Body == "" {
		return nil, delivery.ErrInvalid
	}
	ci, err := mentionContext(p.Mentions)
	if err != nil {
		return nil, err
	}
	r, err := s.interact(ctx, session, p.ChatID, p.MessageID, func(_ context.Context, c interactionClient, i types.MessageInfo) (*waE2E.Message, *waCommon.MessageKey, error) {
		if !i.IsFromMe {
			return nil, nil, delivery.ErrUnsupported
		}
		m := c.BuildEdit(i.Chat, i.ID, &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: &p.Body, ContextInfo: ci}})
		return m, m.GetEditedMessage().GetMessage().GetProtocolMessage().GetKey(), nil
	})
	if err != nil {
		return nil, err
	}
	// The edit worker expects the retained target ID, not the outer ACK.
	r.MessageID = p.MessageID
	return r, nil
}
func (s *Sender) VotePoll(ctx context.Context, session string, p sdk.VotePollRequest) error {
	if len(p.Options) > 12 {
		return delivery.ErrInvalid
	}
	seen := map[string]bool{}
	for _, o := range p.Options {
		if o == "" || seen[o] {
			return delivery.ErrInvalid
		}
		seen[o] = true
	}
	_, err := s.interact(ctx, session, p.ChatID, p.PollMessageID, func(call context.Context, c interactionClient, i types.MessageInfo) (*waE2E.Message, *waCommon.MessageKey, error) {
		m, err := c.BuildPollVote(call, &i, p.Options)
		if errors.Is(err, wm.ErrOriginalMessageSecretNotFound) {
			return nil, nil, &providers.Error{Service: "whatsmeow", Code: "missing_poll_secret", Status: 404}
		}
		if err != nil {
			return nil, nil, delivery.ErrLocalRetry
		}
		u := m.GetPollUpdateMessage()
		if len(u.GetVote().GetEncIV()) != 12 || len(u.GetVote().GetEncPayload()) < 16 {
			return nil, nil, delivery.ErrIncomplete
		}
		return m, u.GetPollCreationMessageKey(), nil
	})
	// A vote sets the complete frozen selection. Retire this client on a lost
	// ACK, but let the vote worker reapply that state on a fresh generation.
	if errors.Is(err, delivery.ErrUncertain) {
		return &providers.Error{Service: "whatsmeow", Code: "vote_ack_missing", Retry: true}
	}
	return err
}
