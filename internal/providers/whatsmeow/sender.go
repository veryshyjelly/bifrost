package whatsmeow

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/providers"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

type Transport interface {
	IsConnected() bool
	IsLoggedIn() bool
	SendMessage(context.Context, types.JID, *waE2E.Message, ...wm.SendRequestExtra) (wm.SendResponse, error)
	MarkRead(context.Context, []types.MessageID, time.Time, types.JID, types.JID, ...types.ReceiptType) error
}

var _ Transport = (*wm.Client)(nil)

type Targets interface {
	NativeQuote(context.Context, string, string, string) (identity.NativeTarget, error)
	NativeUnread(context.Context, string) ([]identity.NativeTarget, error)
	ConfirmNativeRead(context.Context, string, []string) error
}

// Sender belongs to exactly one fresh, authenticated SDK client. A transport
// ambiguity retires this generation. Only the supervisor may replace it.
type Sender struct {
	mu         sync.Mutex
	retired    bool
	retries    *privateRetries
	session    string
	generation context.Context
	check      func() error
	client     Transport
	targets    Targets
}

func NewSender(ctx context.Context, session string, check func() error, c Transport, t Targets) (*Sender, error) {
	if ctx == nil || session == "" || check == nil || c == nil || t == nil {
		return nil, delivery.ErrInvalid
	}
	return &Sender{session: session, generation: ctx, check: check, client: c, targets: t}, nil
}
func (s *Sender) withTransport(ctx context.Context, session string, write func(context.Context) error) error {
	if s.session != session {
		return delivery.ErrInvalid
	}
	if !s.mu.TryLock() {
		return delivery.ErrLocalRetry
	}
	defer s.mu.Unlock()
	if s.retired || ctx.Err() != nil || s.generation.Err() != nil || s.check() != nil || !s.client.IsConnected() || !s.client.IsLoggedIn() {
		return delivery.ErrLocalRetry
	}
	call, cancel := context.WithCancel(ctx)
	defer cancel()
	detach := context.AfterFunc(s.generation, cancel)
	defer detach()
	s.retired = true // A panic during SDK execution is uncertain too.
	err := write(call)
	s.retired = errors.Is(err, delivery.ErrUncertain)
	return err
}
func destination(raw string, group bool) (types.JID, error) {
	if identity.IsPerson(raw) && identity.Normalize(raw) == raw {
		raw = strings.Replace(raw, "@c.us", "@s.whatsapp.net", 1)
	} else if !group || !strings.HasSuffix(raw, "@g.us") {
		return types.EmptyJID, delivery.ErrInvalid
	}
	j, err := types.ParseJID(raw)
	if err != nil || j.User == "" || j != j.ToNonAD() || j.String() != raw {
		return types.EmptyJID, delivery.ErrInvalid
	}
	return j, nil
}

func stanza(session, key string) string { return identity.NativeSendID(session, key) }
func (s *Sender) SendText(ctx context.Context, session string, p sdk.SendTextRequest, key string) (*sdk.MessageResponse, error) {
	if p.Text == "" || p.CustomLinkPreview != nil || p.LinkPreview != nil && *p.LinkPreview {
		return nil, delivery.ErrInvalid
	}
	to, ci, err := s.address(ctx, session, key, p.ChatID, p.QuotedMessageID, p.Mentions)
	if err != nil {
		return nil, err
	}
	body := &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(p.Text), ContextInfo: ci}}
	return s.sendPacket(ctx, to, body, key)
}

func (s *Sender) address(ctx context.Context, session, key, chat, quote string, mentions []string) (types.JID, *waE2E.ContextInfo, error) {
	if session != s.session || !providers.ValidKey(key) {
		return types.EmptyJID, nil, delivery.ErrInvalid
	}
	to, err := destination(chat, true)
	if err != nil {
		return types.EmptyJID, nil, err
	}
	ci, err := mentionContext(mentions)
	if err != nil {
		return types.EmptyJID, nil, err
	}
	if quote != "" {
		target, err := s.targets.NativeQuote(ctx, session, chat, quote)
		if err != nil {
			return types.EmptyJID, nil, err
		}
		author, err := destination(target.Sender, false)
		if err != nil || target.Stanza == "" {
			return types.EmptyJID, nil, delivery.ErrIncomplete
		}
		ci.StanzaID = proto.String(target.Stanza)
		ci.Participant = proto.String(author.String())
		ci.QuotedMessage, err = quotedContent(session, target)
		if err != nil {
			return types.EmptyJID, nil, err
		}
	}
	return to, ci, nil
}
func (s *Sender) sendPacket(ctx context.Context, to types.JID, body *waE2E.Message, key string) (*sdk.MessageResponse, error) {
	var result *sdk.MessageResponse
	err := s.withTransport(ctx, s.session, func(call context.Context) error {
		var err error
		result, err = s.writeRelayPacket(call, to, body, key)
		return err
	})
	return result, err
}

func (s *Sender) writeRelayPacket(call context.Context, to types.JID, body *waE2E.Message, key string) (*sdk.MessageResponse, error) {
	resp, err := s.writePacket(call, to, body, stanza(s.session, key))
	if err != nil {
		return nil, err
	}
	s.rememberPacket(to, resp, body)
	return messageResponse(resp), nil
}

func messageResponse(resp wm.SendResponse) *sdk.MessageResponse {
	return &sdk.MessageResponse{MessageID: resp.ID, Timestamp: resp.Timestamp.Unix()}
}

func (s *Sender) writePacket(call context.Context, to types.JID, body *waE2E.Message, id string) (wm.SendResponse, error) {
	if call.Err() != nil || s.generation.Err() != nil || s.check() != nil {
		return wm.SendResponse{}, delivery.ErrLocalRetry
	}
	resp, err := s.client.SendMessage(call, to, body, wm.SendRequestExtra{ID: id})
	if errors.Is(err, wm.ErrServerReturnedError) {
		return wm.SendResponse{}, &providers.Error{Service: "whatsmeow", Code: "refused"}
	}
	if err != nil || resp.ID != id || resp.Timestamp.Unix() <= 0 {
		return wm.SendResponse{}, delivery.ErrUncertain
	}
	return resp, nil
}

// MarkRead is only for a separate receipt job, never for passive admission.
func (s *Sender) MarkRead(ctx context.Context, session, chat string) error {
	if session != s.session {
		return delivery.ErrInvalid
	}
	to, err := destination(chat, true)
	if err != nil {
		return err
	}
	pending, err := s.targets.NativeUnread(ctx, chat)
	if err != nil {
		return err
	}
	for len(pending) > 0 {
		author, err := destination(pending[0].Sender, false)
		if err != nil {
			return err
		}
		var ids []string
		for len(ids) < len(pending) && len(ids) < 100 && pending[len(ids)].Sender == pending[0].Sender {
			ids = append(ids, pending[len(ids)].Stanza)
		}
		err = s.withTransport(ctx, session, func(call context.Context) error {
			if s.client.MarkRead(call, ids, time.Now(), to, author) != nil {
				return delivery.ErrUncertain
			}
			if s.targets.ConfirmNativeRead(call, chat, ids) != nil {
				return delivery.ErrUncertain
			}
			return nil
		})
		if err != nil {
			return err
		}
		pending = pending[len(ids):]
	}
	return nil
}

func mentionContext(mentions []string) (*waE2E.ContextInfo, error) {
	ci := &waE2E.ContextInfo{}
	for _, m := range mentions {
		jid, err := destination(m, false)
		if err != nil {
			return nil, err
		}
		ci.MentionedJID = append(ci.MentionedJID, jid.String())
	}
	return ci, nil
}
