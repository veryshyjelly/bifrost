package whatsmeow

import (
	"context"
	"strings"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/metadata"
	"github.com/veryshyjelly/bifrost/internal/providers"
	"go.mau.fi/whatsmeow/types"
)

type Groups interface {
	GetGroupInfo(context.Context, types.JID) (*types.GroupInfo, error)
}
type Contacts interface {
	GetContact(context.Context, types.JID) (types.ContactInfo, error)
}
type Phones interface {
	GetPNForLID(context.Context, types.JID) (types.JID, error)
}

// Directory is scoped to one authenticated generation. LID mapping evidence
// comes from the paired device store, never from a roster's display fields.
type Directory struct {
	Session  string
	Check    func() error
	Groups   Groups
	Contacts Contacts
	Phones   Phones
}

var _ metadata.WhatsApp = (*Directory)(nil)

func (d *Directory) ready(ctx context.Context, session string) error {
	if session == "" || session != d.Session || d.Check == nil {
		return delivery.ErrInvalid
	}
	if ctx.Err() != nil || d.Check() != nil {
		return delivery.ErrLocalRetry
	}
	return nil
}
func (d *Directory) Phone(ctx context.Context, session, id string) (*sdk.ContactPhoneResponse, error) {
	if err := d.ready(ctx, session); err != nil {
		return nil, err
	}
	j, err := destination(id, false)
	if err != nil {
		return nil, err
	}
	result := &sdk.ContactPhoneResponse{ContactID: id}
	if j.Server == types.HiddenUserServer {
		if d.Phones == nil {
			return nil, delivery.ErrIncomplete
		}
		j, err = d.Phones.GetPNForLID(ctx, j)
		if err != nil {
			return nil, delivery.ErrLocalRetry
		}
		if err = d.ready(ctx, session); err != nil {
			return nil, err
		}
		if j.IsEmpty() {
			return result, nil
		}
	}
	if _, ok := identity.PhoneID(j.User); !ok || j.Server != types.DefaultUserServer {
		return nil, identity.ErrConflict
	}
	result.Phone = &j.User
	return result, nil
}
func (d *Directory) Contact(ctx context.Context, session, id string) (*sdk.ContactRecord, error) {
	if err := d.ready(ctx, session); err != nil {
		return nil, err
	}
	if d.Contacts == nil {
		return nil, delivery.ErrIncomplete
	}
	j, err := destination(id, false)
	if err != nil {
		return nil, err
	}
	c, err := d.lookupContact(ctx, session, id, j)
	if err != nil {
		return nil, err
	}
	if !c.Found {
		return nil, &providers.Error{Service: "whatsmeow", Operation: "contact", Code: "CONTACT_UNAVAILABLE", Reason: "contact_unavailable"}
	}
	result := &sdk.ContactRecord{ID: id}
	if name := firstName(c.FullName, c.FirstName); name != "" {
		result.Name = &name
		result.IsMyContact = true
	}
	if name := firstName(c.PushName, c.BusinessName); name != "" {
		result.PushName = &name
	}
	return result, nil
}
func (d *Directory) lookupContact(ctx context.Context, session, id string, j types.JID) (types.ContactInfo, error) {
	c, err := d.Contacts.GetContact(ctx, j)
	if err != nil {
		return types.ContactInfo{}, delivery.ErrLocalRetry
	}
	if err = d.ready(ctx, session); err != nil {
		return types.ContactInfo{}, err
	}
	// A paired device may store the contact only under its phone JID.
	// Use the SDK mapping for lookup only; keep the requested LID as identity.
	if !c.Found && j.Server == types.HiddenUserServer && d.Phones != nil {
		mapped, err := d.Phone(ctx, session, id)
		if err != nil {
			return types.ContactInfo{}, err
		}
		if mapped.Phone == nil {
			return c, nil
		}
		c, err = d.Contacts.GetContact(ctx, types.NewJID(*mapped.Phone, types.DefaultUserServer))
		if err != nil {
			return types.ContactInfo{}, delivery.ErrLocalRetry
		}
		if err = d.ready(ctx, session); err != nil {
			return types.ContactInfo{}, err
		}
	}
	return c, nil
}
func firstName(names ...string) string {
	for _, name := range names {
		if n := strings.TrimSpace(name); n != "" {
			return n
		}
	}
	return ""
}
func (d *Directory) Group(ctx context.Context, session, chat string) (*sdk.GroupInfo, error) {
	g, err := d.GroupMetadata(ctx, session, chat)
	if err != nil {
		return nil, err
	}
	return &g.GroupInfo, nil
}
func (d *Directory) GroupMetadata(ctx context.Context, session, chat string) (*metadata.Group, error) {
	if err := d.ready(ctx, session); err != nil {
		return nil, err
	}
	j, err := destination(chat, true)
	if err != nil || j.Server != types.GroupServer || d.Groups == nil || d.Contacts == nil {
		return nil, delivery.ErrInvalid
	}
	g, err := d.Groups.GetGroupInfo(ctx, j)
	if err != nil {
		return nil, delivery.ErrLocalRetry
	}
	if g == nil || g.JID != j || strings.TrimSpace(g.Name) == "" || g.Participants == nil || g.ParticipantCount != 0 && g.ParticipantCount != len(g.Participants) {
		return nil, delivery.ErrIncomplete
	}
	result := &metadata.Group{GroupInfo: sdk.GroupInfo{ID: chat, Name: g.Name, Owner: person(g.OwnerJID), Participants: make([]sdk.GroupParticipant, 0, len(g.Participants))}}
	if !g.GroupCreated.IsZero() {
		result.CreatedAt = g.GroupCreated.Unix()
	}
	if g.TopicDeleted || g.Topic != "" || g.TopicID != "" {
		desc := g.Topic
		if g.TopicDeleted {
			desc = ""
		}
		result.Description = &desc
		result.GroupInfo.Description = desc
	}
	seen := make(map[string]bool)
	for _, p := range g.Participants {
		id := person(p.JID)
		if id == "" || seen[id] {
			return nil, identity.ErrConflict
		}
		seen[id] = true
		if err = d.ready(ctx, session); err != nil {
			return nil, err
		}
		c, err := d.lookupContact(ctx, session, id, p.JID.ToNonAD())
		if err != nil {
			return nil, err
		}
		member := sdk.GroupParticipant{ID: id, IsAdmin: p.IsAdmin, IsSuperAdmin: p.IsSuperAdmin}
		if c.Found {
			member.Name = firstName(c.FullName, c.FirstName, c.PushName, c.BusinessName)
		}
		result.Participants = append(result.Participants, member)
	}
	if err = d.ready(ctx, session); err != nil {
		return nil, err
	}
	return result, nil
}
