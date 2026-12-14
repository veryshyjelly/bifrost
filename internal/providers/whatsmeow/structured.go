package whatsmeow

import (
	"context"
	"math"
	"strings"
	"unicode/utf8"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"go.mau.fi/whatsmeow/proto/waE2E"
)

func (s *Sender) SendLocation(ctx context.Context, session string, p sdk.SendLocationRequest, key string) (*sdk.MessageResponse, error) {
	if math.IsNaN(p.Latitude) || math.IsNaN(p.Longitude) || math.Abs(p.Latitude) > 90 || math.Abs(p.Longitude) > 180 {
		return nil, delivery.ErrInvalid
	}
	to, ci, err := s.address(ctx, session, key, p.ChatID, p.QuotedMessageID, nil)
	if err != nil {
		return nil, err
	}
	loc := &waE2E.LocationMessage{DegreesLatitude: &p.Latitude, DegreesLongitude: &p.Longitude, ContextInfo: ci}
	if p.Description != "" {
		loc.Name = &p.Description
	}
	if p.Address != "" {
		loc.Address = &p.Address
	}
	return s.sendPacket(ctx, to, &waE2E.Message{LocationMessage: loc}, key)
}

func (s *Sender) SendContact(ctx context.Context, session string, p sdk.SendContactRequest, key string) (*sdk.MessageResponse, error) {
	number := strings.TrimPrefix(p.ContactNumber, "+")
	if _, ok := identity.PhoneID(number); !ok || strings.ContainsAny(p.ContactName, "\r\n\x00") {
		return nil, delivery.ErrInvalid
	}
	to, ci, err := s.address(ctx, session, key, p.ChatID, p.QuotedMessageID, nil)
	if err != nil {
		return nil, err
	}
	name := p.ContactName
	if name == "" {
		name = p.ContactNumber
	}
	escaped := strings.NewReplacer(`\`, `\\`, `,`, `\,`, `;`, `\;`).Replace(name)
	card := "BEGIN:VCARD\r\nVERSION:3.0\r\nN:;" + escaped + ";;;\r\nFN:" + escaped + "\r\nTEL;TYPE=CELL:" + p.ContactNumber + "\r\nEND:VCARD\r\n"
	return s.sendPacket(ctx, to, &waE2E.Message{ContactMessage: &waE2E.ContactMessage{DisplayName: &name, Vcard: &card, ContextInfo: ci}}, key)
}

type pollBuilder interface {
	BuildPollCreation(string, []string, int) *waE2E.Message
}

func (s *Sender) SendPoll(ctx context.Context, session string, p sdk.SendPollRequest, key string) (*sdk.MessageResponse, error) {
	builder, ok := s.client.(pollBuilder)
	if !ok {
		return nil, delivery.ErrUnsupported
	}
	if strings.TrimSpace(p.Name) == "" || utf8.RuneCountInString(p.Name) > 255 || len(p.Options) < 2 || len(p.Options) > 12 {
		return nil, delivery.ErrInvalid
	}
	seen := map[string]bool{}
	for _, o := range p.Options {
		if strings.TrimSpace(o) == "" || seen[o] {
			return nil, delivery.ErrInvalid
		}
		seen[o] = true
	}
	to, ci, err := s.address(ctx, session, key, p.ChatID, p.QuotedMessageID, nil)
	if err != nil {
		return nil, err
	}
	count := 1
	if p.AllowMultipleAnswers != nil && *p.AllowMultipleAnswers {
		count = 0
	}
	msg := builder.BuildPollCreation(p.Name, p.Options, count)
	if msg.GetPollCreationMessage() == nil || len(msg.GetMessageContextInfo().GetMessageSecret()) != 32 {
		return nil, delivery.ErrIncomplete
	}
	msg.PollCreationMessage.ContextInfo = ci
	return s.sendPacket(ctx, to, msg, key)
}
