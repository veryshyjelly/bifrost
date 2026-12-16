package devicestore

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/veryshyjelly/bifrost/internal/identity"
	"github.com/veryshyjelly/bifrost/internal/postgres"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

var ErrPair = errors.New("native pairing not confirmed; inspect both stores before retrying")
var phoneUser = regexp.MustCompile(`^[1-9][0-9]{6,14}$`)

// PresentQR must only display the current code in a private operator UI.
// Never log the code or return it through a diagnostic or bridge channel.
type PresentQR func(context.Context, string) error

// Pair saves a first-link checkpoint for the lab. The non-device phone JID must
// be supplied independently. Existing devices are never adopted or reset.
func Pair(ctx context.Context, bridge *postgres.Store, account, dsn string, phone types.JID, show PresentQR) error {
	if show == nil {
		return ErrPair
	}
	return pair(ctx, bridge, account, dsn, phone, qrLink(show))
}

func qrLink(show PresentQR) linkDevice {
	return func(ctx context.Context, d *store.Device, allow func(types.JID) bool) error {
		c := whatsmeow.NewClient(d, nil)
		c.BackgroundEventCtx = ctx
		c.EnableAutoReconnect = false
		c.InitialAutoReconnect = false
		c.DisableLoginAutoReconnect = true
		c.ManualHistorySyncDownload = true
		c.DisableManualHistorySyncReceipt = true
		c.AutomaticMessageRerequestFromPhone = false
		c.PrePairCallback = func(id types.JID, _, _ string) bool { return allow(id) }
		// QR success confirms key exchange, not a logged-in socket. Let the
		// server request a fresh authenticated connection (515) before closing
		// the pairing client. Never reconnect this unbuffered client in place.
		reconnect := make(chan struct{}, 1)
		handler := c.AddEventHandler(func(raw any) {
			if _, ok := raw.(*events.ManualLoginReconnect); ok {
				select {
				case reconnect <- struct{}{}:
				default:
				}
			}
		})
		defer c.RemoveEventHandler(handler)
		defer c.Disconnect()
		qr, err := c.GetQRChannel(ctx)
		if err != nil || c.ConnectContext(ctx) != nil {
			return ErrPair
		}
		for {
			select {
			case <-ctx.Done():
				return ErrPair
			case item, ok := <-qr:
				if !ok {
					return ErrPair
				}
				switch item.Event {
				case whatsmeow.QRChannelEventCode:
					if item.Code == "" || ctx.Err() != nil || show(ctx, item.Code) != nil {
						return ErrPair
					}
				case whatsmeow.QRChannelSuccess.Event:
					select {
					case <-reconnect:
						return nil
					case <-ctx.Done():
						return ErrPair
					case <-time.After(5 * time.Second):
						// Preserve a completed key exchange even if the server closed
						// before sending the reconnect notification. RunInbox verifies login.
						return nil
					}
				default:
					return ErrPair
				}
			}
		}
	}
}

type linkDevice func(context.Context, *store.Device, func(types.JID) bool) error

func pair(ctx context.Context, bridge *postgres.Store, account, dsn string, phone types.JID, link linkDevice) error {
	return pairThen(ctx, bridge, account, dsn, phone, link, nil)
}

type afterPair func(context.Context, *postgres.RuntimeLease, *deviceStore, func() error, [32]byte) error

func pairThen(ctx context.Context, bridge *postgres.Store, account, dsn string, phone types.JID, link linkDevice, after afterPair) error {
	if bridge == nil || account == "" || phone != types.NewJID(phone.User, types.DefaultUserServer) || !phoneUser.MatchString(phone.User) {
		return ErrIdentity
	}
	timeout := 3 * time.Minute
	if after != nil {
		timeout += 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return withOwnership(ctx, bridge, account, dsn, func(ctx context.Context, lease *postgres.RuntimeLease, c *deviceStore, check func() error) error {
		expected, valid := identity.PhoneID(phone.User)
		retained, found, err := bridge.SelfIdentity(ctx, account)
		if err != nil || !valid || (found && retained != expected) {
			return ErrIdentity
		}
		saved, err := lease.DeviceFingerprint(ctx)
		if err != nil {
			return err
		}
		if after != nil && (!found || verifyInbox(ctx, c.raw) != nil || verifyPendingSync(ctx, c.raw) != nil || lease.CheckUnusedLink(ctx) != nil) {
			return ErrIdentity
		}
		if saved != [32]byte{} {
			return ErrIdentity
		}
		existing, err := c.GetAllDevices(ctx)
		if err != nil || len(existing) != 0 {
			return ErrIdentity
		}
		d := c.NewDevice()
		protectDevice(d)
		allow := func(id types.JID) bool { return id.Device != 0 && id.ToNonAD() == phone && check() == nil }
		if check() != nil || link(ctx, d, allow) != nil || !allow(d.GetJID()) {
			return ErrPair
		}
		// SDK success alone is not evidence that the same device survived a reload.
		devices, err := c.GetAllDevices(ctx)
		if err != nil || len(devices) != 1 {
			return ErrPair
		}
		fp := Fingerprint(d)
		if fp == [32]byte{} || Fingerprint(devices[0]) != fp || check() != nil {
			return ErrPair
		}
		if err := lease.BindDevice(ctx, fp); err != nil {
			return err
		}
		if after == nil {
			return nil
		}
		return after(ctx, lease, c, check, fp)
	})
}
