package whatsmeow

import (
	"context"
	"errors"

	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/providers"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// Generation groups only capabilities bound to the same authenticated device.
// A fresh client and sender are required after any disconnect.
type Generation struct {
	*Sender
	*Directory
	*MediaSource
	self     types.JID
	pictures pictureLookup
}

type pictureLookup interface {
	GetProfilePictureInfo(context.Context, types.JID, *wm.GetProfilePictureParams) (*types.ProfilePictureInfo, error)
}

type GenerationStore interface {
	retryEvidence
	Targets
	MediaStore
	Admission
}

// PrepareGeneration installs HTTP limits before ConnectContext. The returned
// capabilities must not be published until the supervisor verifies login.
func PrepareGeneration(ctx context.Context, c *wm.Client, store GenerationStore, check func() error, session string, fp [32]byte, max int64, allowRetry func() bool) (*Generation, Receiver, error) {
	if ctx == nil || check == nil || c == nil || c.Store == nil || store == nil || fp == [32]byte{} || c.Store.Contacts == nil || c.Store.LIDs == nil {
		return nil, Receiver{}, delivery.ErrInvalid
	}
	self := c.Store.GetJID()
	if self.Server != types.DefaultUserServer || person(self) == "" {
		return nil, Receiver{}, identity.ErrConflict
	}
	guard := func() error {
		if ctx.Err() != nil || !c.IsConnected() || !c.IsLoggedIn() || c.Store.GetJID() != self {
			return delivery.ErrLocalRetry
		}
		return check()
	}
	sender, err := NewSender(ctx, session, guard, c, store)
	if err != nil {
		return nil, Receiver{}, err
	}
	source, err := NewMediaSource(sender, store, max)
	if err != nil {
		return nil, Receiver{}, err
	}
	if allowRetry != nil {
		sender.retries = &privateRetries{
			evidence: store, addresses: c.Store.LIDs, fingerprint: fp, active: allowRetry,
			self: self.ToNonAD(), lid: c.Store.GetLID().ToNonAD(),
		}
	}
	// The SDK treats a nil callback as permission. A generation without
	// a worker gate must explicitly decline every device retry.
	c.PreRetryCallback = sender.allowPrivateRetry
	d := &Directory{Session: session, Check: guard, Groups: c, Contacts: c.Store.Contacts, Phones: c.Store.LIDs}
	g := &Generation{Sender: sender, Directory: d, MediaSource: source, self: self, pictures: c}
	return g, Receiver{Store: store, Session: session, Fingerprint: fp, Self: self, LID: c.Store.GetLID(), Votes: c, media: source}, nil
}

func (g *Generation) Session(ctx context.Context, session string) (*sdk.SessionResponse, error) {
	if err := g.ready(ctx, session); err != nil {
		return nil, err
	}
	if _, ok := identity.PhoneID(g.self.User); !ok || g.self.Server != types.DefaultUserServer {
		return nil, identity.ErrConflict
	}
	phone := g.self.User
	return &sdk.SessionResponse{ID: session, Phone: &phone, Status: "ready", EngineLoaded: true}, nil
}

func (g *Generation) PictureURL(ctx context.Context, session, id string) (*string, error) {
	if err := g.ready(ctx, session); err != nil {
		return nil, err
	}
	jid, err := destination(id, true)
	if err != nil {
		return nil, err
	}
	picture, err := g.pictures.GetProfilePictureInfo(ctx, jid, nil)
	if guard := g.ready(ctx, session); guard != nil {
		return nil, guard
	}
	if errors.Is(err, wm.ErrProfilePictureNotSet) {
		return nil, nil
	}
	if errors.Is(err, wm.ErrProfilePictureUnauthorized) {
		return nil, &providers.Error{Service: "whatsmeow", Operation: "picture", Code: "PICTURE_PRIVATE", Reason: "permission"}
	}
	// Only the SDK read is budgeted. Generation loss above and all upload
	// uncertainty remain fenced independently of the metadata retry count.
	if err != nil || picture == nil || picture.URL == "" {
		return nil, &providers.Error{Service: "whatsmeow", Operation: "picture", Code: "PICTURE_READ_FAILED", Reason: "read_failed", Retry: true}
	}
	return &picture.URL, nil
}
