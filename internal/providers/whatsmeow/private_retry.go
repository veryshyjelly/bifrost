package whatsmeow

import (
	"context"
	"crypto/sha256"
	"log/slog"
	"time"

	"github.com/veryshyjelly/bifrost/internal/identity"
	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

type retryEvidence interface {
	CanRetryNative(context.Context, [32]byte, identity.NativeSendReceipt) (bool, error)
}

type retryAddresses interface {
	Phones
	GetLIDForPN(context.Context, types.JID) (types.JID, error)
}

// Only the active native dispatch generation has a gate. The SDK owns its
// 256-message cache; never copy message bodies or restore it after disconnect.
// Sender.mu protects the ring, invalidations and per-device counters.
type privateRetries struct {
	evidence    retryEvidence
	addresses   retryAddresses
	self, lid   types.JID
	fingerprint [32]byte
	active      func() bool
	recent      [256]*retryPacket
	next        int
}

type retryPacket struct {
	ack      identity.NativeSendReceipt
	to, wire types.JID
	digest   [32]byte
	until    time.Time
	last     map[uint16]int
}

func packetDigest(m *waE2E.Message) ([32]byte, error) {
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	return sha256.Sum256(b), err
}

// The SDK caches before writing, including on a lost ACK. Register only
// original relay packets after validating the response, never interactions.
func (s *Sender) rememberPacket(to types.JID, resp wm.SendResponse, msg *waE2E.Message) {
	r := s.retries
	if r == nil || !r.privatePeer(to) || !r.privatePeer(resp.Chat) {
		return
	}
	if prior := r.find(resp.ID); prior != nil {
		// A second write under an existing ID is not a fresh retry budget.
		prior.until = time.Time{}
		return
	}
	digest, err := packetDigest(msg)
	if err != nil {
		return
	}
	r.recent[r.next] = &retryPacket{
		ack: identity.NativeSendReceipt{Session: s.session, Self: person(r.self), Chat: person(to), Stanza: resp.ID, Timestamp: resp.Timestamp.Unix()},
		to:  to, wire: resp.Chat, digest: digest,
		until: time.Now().Add(10 * time.Minute), last: make(map[uint16]int),
	}
	r.next = (r.next + 1) % len(r.recent)
}

func (r *privateRetries) privatePeer(j types.JID) bool {
	return j == j.ToNonAD() && person(j) != "" && !j.IsBot() && j != r.self && j != r.lid
}

// Invalidate before an edit or revoke leaves the sender, even if the
// outcome has not reached the database or remains uncertain.
func (s *Sender) invalidateRetry(id string) {
	if s.retries != nil {
		if p := s.retries.find(id); p != nil {
			p.until = time.Time{}
		}
	}
}

func (r *privateRetries) find(id string) *retryPacket {
	for _, p := range r.recent {
		if p != nil && p.ack.Stanza == id {
			return p
		}
	}
	return nil
}

// The pinned SDK resolves a phone address to a LID before caching. Bind
// both the original plan and the actual wire destination. A receipt cannot
// introduce an alias, even if the device's mapping changed after the send.
func (r *privateRetries) matches(ctx context.Context, p *retryPacket, receipt *events.Receipt) bool {
	peer, alt := receipt.Chat, receipt.SenderAlt.ToNonAD()
	if !alt.IsEmpty() && (!r.privatePeer(alt) || peer.Server == alt.Server || receipt.SenderAlt.Device != receipt.Sender.Device) {
		return false
	}
	var pn, lid types.JID
	for _, addr := range [...]types.JID{p.to, p.wire, peer, alt} {
		if addr == types.EmptyJID {
			continue
		}
		switch addr.Server {
		case types.DefaultUserServer:
			if !pn.IsEmpty() && pn != addr {
				return false
			}
			pn = addr
		case types.HiddenUserServer:
			if !lid.IsEmpty() && lid != addr {
				return false
			}
			lid = addr
		default:
			return false
		}
	}
	if pn.IsEmpty() || lid.IsEmpty() {
		return true
	}
	mapped, err := r.addresses.GetLIDForPN(ctx, pn)
	if err != nil || mapped != lid {
		return false
	}
	back, err := r.addresses.GetPNForLID(ctx, lid)
	return err == nil && back == pn
}

// allowPrivateRetry only authorizes the SDK's device-specific, same-ID
// response. It never calls SendMessage, fetches a body or confirms a send.
func (s *Sender) allowPrivateRetry(receipt *events.Receipt, id types.MessageID, count int, msg *waE2E.Message) bool {
	r := s.retries
	if r == nil || receipt == nil || msg == nil || receipt.Type != types.ReceiptTypeRetry || count < 1 || count > 4 {
		return false
	}
	if !identity.NativeSendFormat(id) || len(receipt.MessageIDs) != 1 || receipt.MessageIDs[0] != id {
		return false
	}
	peer := receipt.Chat
	if receipt.IsFromMe || receipt.IsGroup || !receipt.MessageSender.IsEmpty() || !receipt.RecipientAlt.IsEmpty() ||
		receipt.Sender.ToNonAD() != peer || !r.privatePeer(peer) {
		return false
	}
	ctx, cancel := context.WithTimeout(s.generation, 3*time.Second)
	defer cancel()
	// A fast receipt can race SendMessage's return and the worker commit.
	// Never block an SDK callback on the sender lock or poll after shutdown.
	for delay := 10 * time.Millisecond; ; delay *= 2 {
		if ctx.Err() != nil || !r.active() {
			return false
		}
		if s.mu.TryLock() {
			p := r.find(id)
			valid := !s.retired && p != nil && p.permits(receipt.Sender.Device, count)
			s.mu.Unlock()
			if !valid {
				return false
			}
			digest, err := packetDigest(msg)
			if err != nil || digest != p.digest || !r.matches(ctx, p, receipt) {
				return false
			}
			ok, err := r.evidence.CanRetryNative(ctx, r.fingerprint, p.ack)
			if err != nil {
				return false
			}
			if ok {
				if !s.reserveRetry(ctx, p, receipt.Sender.Device, count) {
					return false
				}
				// This is permission, not a successful resend or a read receipt.
				slog.InfoContext(ctx, "native private retry authorized", "count", count)
				return true
			}
		}
		if delay > 160*time.Millisecond {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(delay):
		}
	}
}

// Neither the device store nor PostgreSQL is consulted under the sender
// lock. Recheck the generation, packet and budget after those reads.
func (s *Sender) reserveRetry(ctx context.Context, p *retryPacket, device uint16, count int) bool {
	r := s.retries
	if ctx.Err() != nil || s.check() != nil || !r.active() || !s.mu.TryLock() {
		return false
	}
	defer s.mu.Unlock()
	if ctx.Err() != nil || s.retired || !s.client.IsConnected() || !s.client.IsLoggedIn() ||
		r.find(p.ack.Stanza) != p || !p.permits(device, count) {
		return false
	}
	p.last[device] = count
	return true
}

func (p *retryPacket) permits(device uint16, count int) bool {
	last := p.last[device]
	return time.Now().Before(p.until) && count > last && (last != 0 || len(p.last) < 5)
}
