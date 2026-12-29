package postgres

import (
	"context"
	"encoding/json"
	"reflect"

	"github.com/veryshyjelly/bifrost/internal/delivery"
	"github.com/veryshyjelly/bifrost/internal/postgres/db"
	"github.com/veryshyjelly/bifrost/internal/relay"
)

func (s *Store) PrepareNativeMentionFallback(ctx context.Context, j delivery.Job, key string, refused relay.NativeMentionRefusal) (relay.NativePlan, error) {
	var result relay.NativePlan
	err := s.withClaim(ctx, j, func(q *db.Queries, row db.Job) error {
		owner, p, err := nativePlan(ctx, q, row.AccountID, key)
		if err != nil {
			return err
		}
		if owner.JobID != row.ID || p.Complete || p.Repair != nil {
			return delivery.ErrInvalid
		}
		slot, effectKey, err := p.PacketSlot(refused.Part, refused.Role)
		if err != nil || effectKey != refused.EffectKey || slot.MentionFallback != nil {
			return delivery.ErrInvalid
		}
		packet, _, request, err := slot.FrozenRequest(effectKey)
		if err != nil || !reflect.DeepEqual(packet, refused.Packet) {
			return delivery.ErrInvalid
		}
		fallback, ok := relay.BotMentionLinkFallback(packet)
		if !ok {
			return delivery.ErrInvalid
		}
		effect, err := q.GetEffect(ctx, db.GetEffectParams{AccountID: row.AccountID, EffectKey: effectKey})
		if err != nil {
			return err
		}
		if effect.JobID != row.ID || effect.State != "pending" || !sameNativePacket(effect.Request, request) {
			return delivery.ErrUncertain
		}
		unknown, err := q.HasUncertainEffect(ctx, row.ID)
		if err != nil {
			return err
		}
		if unknown {
			return delivery.ErrUncertain
		}
		sending, err := q.HasSendingEffect(ctx, row.ID)
		if err != nil {
			return err
		}
		if sending {
			return delivery.ErrInFlight
		}
		discarded, err := q.DiscardEffect(ctx, db.DiscardEffectParams{AccountID: row.AccountID, JobID: row.ID, EffectKey: effectKey})
		if err != nil {
			return err
		}
		if discarded != 1 {
			return delivery.ErrClaimLost
		}
		if packet.Kind == "text" && refused.Role == "" {
			// Preserve the existing text plan shape and :original effect key.
			slot.Fallback, slot.UseFallback = &fallback, true
		} else {
			slot.MentionFallback = &fallback
		}
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if err := q.UpdateNativePlan(ctx, db.UpdateNativePlanParams{AccountID: row.AccountID, PlanKey: key, Payload: raw}); err != nil {
			return err
		}
		result = p
		return nil
	})
	return result, err
}
