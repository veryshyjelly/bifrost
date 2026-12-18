package whatsmeow

import (
	"context"
	"errors"
	"github.com/veryshyjelly/bifrost/internal/providers"
	"testing"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

type pictureFixture struct {
	err   error
	jid   types.JID
	after func()
}

func (p *pictureFixture) GetProfilePictureInfo(_ context.Context, j types.JID, _ *wm.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
	p.jid = j
	if p.after != nil {
		p.after()
	}
	return &types.ProfilePictureInfo{URL: "https://example.invalid/photo"}, p.err
}
func TestGenerationIdentityAndPictureFence(t *testing.T) {
	ctx := t.Context()
	var stopped error
	p := &pictureFixture{}
	g := Generation{self: types.NewADJID("12025550123", 0, 2), Directory: &Directory{Session: "session", Check: func() error { return stopped }}, pictures: p}
	state, err := g.Session(ctx, "session")
	if err != nil || state.Phone == nil || *state.Phone != "12025550123" || state.ID != "session" {
		t.Fatal("session", err)
	}
	g.self = types.NewJID("12025550123", types.HiddenUserServer)
	if _, err = g.Session(ctx, "session"); err == nil {
		t.Fatal("derived phone from LID")
	}
	if _, err = g.PictureURL(ctx, "other", packetChat); err == nil || !p.jid.IsEmpty() {
		t.Fatal("wrong session")
	}
	url, err := g.PictureURL(ctx, "session", "123@g.us")
	if err != nil || url == nil || p.jid.Server != types.GroupServer {
		t.Fatal("group", err)
	}
	p.err = wm.ErrProfilePictureNotSet
	if url, err = g.PictureURL(ctx, "session", packetChat); err != nil || url != nil {
		t.Fatal("absent photo", err)
	}
	p.err = wm.ErrProfilePictureUnauthorized
	var failure *providers.Error
	if url, err = g.PictureURL(ctx, "session", packetChat); !errors.As(err, &failure) || failure.Retry || failure.Uncertain || url != nil {
		t.Fatal("permission failure treated as absence")
	}
	p.err = errors.New("transport")
	if _, err = g.PictureURL(ctx, "session", packetChat); !errors.As(err, &failure) || !failure.Retry || failure.Uncertain {
		t.Fatal("read failure not budgeted", err)
	}
	p.err = nil
	p.after = func() { stopped = delivery.ErrLocalRetry }
	if url, err = g.PictureURL(ctx, "session", packetChat); err == nil || url != nil {
		t.Fatal("stale picture")
	}
}
