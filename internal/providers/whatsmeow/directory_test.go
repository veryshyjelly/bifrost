package whatsmeow

import (
	"context"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"go.mau.fi/whatsmeow/types"
	"testing"
)

type roster struct {
	g     types.GroupInfo
	phone types.JID
}

func (r *roster) GetPNForLID(context.Context, types.JID) (types.JID, error) { return r.phone, nil }
func (r *roster) GetContact(context.Context, types.JID) (types.ContactInfo, error) {
	return types.ContactInfo{Found: true, FullName: "Alice", PushName: "A", RedactedPhone: "12025550124"}, nil
}
func (r *roster) GetGroupInfo(context.Context, types.JID) (*types.GroupInfo, error) { return &r.g, nil }
func TestDirectoryProvenance(t *testing.T) {
	ctx := t.Context()
	lid := types.NewJID("998877", types.HiddenUserServer)
	r := &roster{g: types.GroupInfo{JID: types.NewJID("123", types.GroupServer), GroupName: types.GroupName{Name: "Friends"}, Participants: []types.GroupParticipant{{JID: lid, DisplayName: "12025550124", IsAdmin: true}}}}
	d := &Directory{Session: "s", Check: func() error { return nil }, Groups: r, Contacts: r, Phones: r}
	c, err := d.Contact(ctx, "s", lid.String())
	if err != nil || *c.Name != "Alice" || c.Number != nil || c.ID != lid.String() {
		t.Fatal(c, err)
	}
	phone, err := d.Phone(ctx, "s", lid.String())
	if err != nil || phone.Phone != nil {
		t.Fatal("invented phone")
	}
	r.phone = lid
	if _, err = d.Phone(ctx, "s", lid.String()); err != identity.ErrConflict {
		t.Fatal(err)
	}
	r.phone = types.NewJID("12025550123", types.DefaultUserServer)
	phone, err = d.Phone(ctx, "s", lid.String())
	if err != nil || *phone.Phone != r.phone.User {
		t.Fatal(err)
	}
	g, err := d.GroupMetadata(ctx, "s", "123@g.us")
	if err != nil || g.Description != nil || len(g.Participants) != 1 || g.Participants[0].ID != lid.String() || g.Participants[0].Name != "Alice" || g.Participants[0].Number != "" || !g.Participants[0].IsAdmin {
		t.Fatal(g, err)
	}
	r.g.TopicDeleted = true
	g, err = d.GroupMetadata(ctx, "s", "123@g.us")
	if err != nil || g.Description == nil || *g.Description != "" {
		t.Fatal("explicit clear lost")
	}
	r.g.ParticipantCount = 2
	if _, err = d.Group(ctx, "s", "123@g.us"); err == nil {
		t.Fatal("incomplete roster accepted")
	}
	if _, err = d.Contact(ctx, "other", lid.String()); err == nil {
		t.Fatal("session mismatch")
	}
}
