package relay

import (
	"context"
	"encoding/json"
	"io"
	"reflect"
	"strconv"

	"github.com/go-telegram/bot/models"
	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/attachments"
	"github.com/veryshyjelly/bifrost/internal/control"
	"github.com/veryshyjelly/bifrost/internal/conversation"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/presentation"
)

type NativeContact struct{ Name, Number, VCard string }

// NativePacket freezes a Telegram destination, presentation and optional media
// reference. Fallback packets are saved alternatives with separate effect keys.
type NativePacket struct {
	Kind          string
	Target        control.Target
	Body          presentation.Value
	ReplyTo       int64
	Asset         *attachments.Asset
	Location      *sdk.MessageLocation
	Contact       *NativeContact
	Markup        *models.InlineKeyboardMarkup
	NoMapping     bool
	Fallback      *NativePacket
	FallbackLabel *NativePacket
	UseFallback   bool
	// MentionFallback belongs to this exact upload or overflow label, not
	// the choice between a prepared upload and its original document.
	MentionFallback *NativePacket `json:",omitempty"`
}
type PollChoice struct{ ID, Value string }
type PollAction struct {
	ID, Session, ChatID, MessageID, Choice string
	Target                                 control.Target
	OwnerID, ExpiresAt                     int64
	Multiple                               bool
}

// NativePlan retains source content, selected route and prepared upload bytes
// for native delivery. History and Status use the same packet receipt machinery
// while retaining their own origin and batch identity.
type NativePlan struct {
	Key                                                              string `json:"key"`
	Direction                                                        string `json:"direction"`
	Format                                                           string
	WhatsAppChat, WhatsAppMessage, BotID                             string
	TelegramChat, ThreadID, OwnerID                                  int64
	Prefix, Origin, HistoryRun, HistoryMode, Day, ReturnKey, Session string
	Route                                                            conversation.Route
	Source                                                           identity.Source
	Message                                                          sdk.ChatHistoryMessage
	Presentation                                                     presentation.Options
	Content                                                          *presentation.Value `json:",omitempty"`
	PreparedUpload                                                   *attachments.Asset  `json:",omitempty"`
	PreparedKind, MediaNotice                                        string              `json:",omitempty"`
	Repairs                                                          int                 `json:",omitempty"`
	Repair                                                           *NativeRepair       `json:",omitempty"`
	Packets                                                          []NativePacket
	SourceAsset                                                      *attachments.Asset
	PollChoices                                                      []PollChoice
	ControlTTL                                                       int
	Complete                                                         bool `json:"-"`
}

// NativeRepair freezes a replacement destination before any packet is received.
// Its topic creation guard survives uncertain provider acknowledgements.
type NativeRepair struct {
	Reason, Prefix, TopicKey, TopicName string
	Target                              control.Target
	Management                          int64
	CreateTopic                         bool
}

func (p NativePlan) PartKey(part int) string { return p.Prefix + ":packet:" + strconv.Itoa(part) }

// PacketSlot identifies the selected presentation before mention substitution.
// A saved document and its optional label have independent effects.
func (p NativePlan) PacketSlot(part int, role string) (*NativePacket, string, error) {
	if part < 0 || part >= len(p.Packets) {
		return nil, "", delivery.ErrInvalid
	}
	packet := &p.Packets[part]
	key := p.PartKey(part)
	if role == "label" && packet.UseFallback && packet.FallbackLabel != nil {
		return packet.FallbackLabel, key + ":original-label", nil
	}
	if role != "" {
		return nil, "", delivery.ErrInvalid
	}
	if packet.UseFallback {
		if packet.Fallback == nil {
			return nil, "", delivery.ErrInvalid
		}
		return packet.Fallback, key + ":original", nil
	}
	return packet, key, nil
}

// FrozenPacket resolves the same key and request for dispatch and receipt checks.
// Never include plan bookkeeping in the immutable effect request.
func (p NativePlan) FrozenPacket(part int, role string) (NativePacket, string, json.RawMessage, error) {
	slot, key, err := p.PacketSlot(part, role)
	if err != nil {
		return NativePacket{}, "", nil, err
	}
	return slot.FrozenRequest(key)
}

// FrozenRequest freezes this particular slot, even when the plan has since
// selected its document. A refusal must match the upload's actual effect.
func (packet NativePacket) FrozenRequest(key string) (NativePacket, string, json.RawMessage, error) {
	linked := packet.MentionFallback
	packet.UseFallback = false
	packet.Fallback, packet.FallbackLabel, packet.MentionFallback = nil, nil, nil
	if linked != nil {
		expected, ok := BotMentionLinkFallback(packet)
		if !ok || !reflect.DeepEqual(expected, *linked) {
			return NativePacket{}, "", nil, delivery.ErrInvalid
		}
		packet = *linked
		key += ":mention-link"
	}
	raw, err := json.Marshal(packet)
	return packet, key, raw, err
}

type NativeTelegram interface {
	SendPacket(context.Context, NativePacket, io.Reader) (*models.Message, error)
}
type NativeClients func(context.Context, string, string) (NativeTelegram, error)
type NativeStore interface {
	MessageRevoked(context.Context, string, string, string) (bool, error)
	MessageComplete(context.Context, string, string, string) (bool, error)
	SelfIdentity(context.Context, string) (string, bool, error)
	SaveSelfIdentity(context.Context, delivery.Job, string) error
	NormalizeIncoming(context.Context, delivery.Job) (identity.Source, error)
	ConversationRoute(context.Context, string, string) (conversation.Route, bool, error)
	RelayEcho(context.Context, string, string, string) (Echo, error)
	WhatsAppQuote(context.Context, string, string, string, string, int64, int64) (Mapping, bool, error)
	NativePlan(context.Context, string, string) (NativePlan, bool, error)
	RelayPlan(context.Context, string, string) (Plan, bool, error)
	PrepareNative(context.Context, delivery.Job, NativePlan) (NativePlan, error)
	RecordNative(context.Context, delivery.Job, string, int, string) error
	CompleteNative(context.Context, delivery.Job, string) error
	RefuseNativePacket(context.Context, delivery.Job, string, int) error
	ArchivedAsset(context.Context, string, string, string) (attachments.Asset, bool, error)
	ArchivedMedia(context.Context, string, string, string) (string, *models.Message, bool, error)
	HistoryQuote(context.Context, string, string, string, string, int64, int64) (Mapping, bool, error)
}
type NativeOptions struct {
	Session             string
	OwnerID, Management int64
	MaxBytes            int64
	Mentions            Mentions
	Identity            NativeIdentity
	ControlTTL          int
	TextResume          interface {
		ResumeIncoming(context.Context, delivery.Job, *delivery.Effects, string) error
	}
}
type NativeIdentity interface {
	Session(context.Context, string) (*sdk.SessionResponse, error)
	Group(context.Context, string, string) (*sdk.GroupInfo, error)
}
type Native struct {
	store   NativeStore
	routing Routing
	clients NativeClients
	assets  *attachments.Assets
	sources *attachments.Sources
	codec   *attachments.Codec
	c       NativeOptions
}

func NewNative(store NativeStore, routing Routing, clients NativeClients, assets *attachments.Assets, sources *attachments.Sources, codec *attachments.Codec, c NativeOptions) (*Native, error) {
	if c.ControlTTL == 0 {
		c.ControlTTL = 600
	}
	if store == nil || routing == nil || clients == nil || assets == nil || sources == nil || codec == nil || c.Identity == nil || c.Session == "" || c.OwnerID <= 0 || c.Management >= 0 || c.MaxBytes < 1024 || c.ControlTTL < 5 || c.ControlTTL > 86400 {
		return nil, delivery.ErrInvalid
	}
	return &Native{store: store, routing: routing, clients: clients, assets: assets, sources: sources, codec: codec, c: c}, nil
}
