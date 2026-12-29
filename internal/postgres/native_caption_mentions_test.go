package postgres

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"
	sdk "github.com/veryshyjelly/OpenWA/sdk/go"
	"github.com/veryshyjelly/bifrost/internal/delivery"
)

const restrictedMention = "Bad Request: BOT_ACCESS_RESTRICTED"

func captionFixture(t *testing.T, caption string) *nativeFixture {
	t.Helper()
	f := newRelayFixture(t, nil, true)
	prepareMentions(t, f)
	f.bind(t, "201", mentionBob)
	n := newNativeFixture(t, f)
	n.failMethod, n.failCode, n.failDescription, n.failOnlyNativeMentions = "sendPhoto", 400, restrictedMention, true
	m := sourceEvent(t, "caption", mentionGroup, map[string]any{
		"type": sdk.MsgImage, "media": sdk.ChatHistoryMedia{Mimetype: "image/png"},
		"author": mentionBob, "isGroup": true, "body": caption, "mentionedIds": []string{mentionAlice},
	})
	if !fixtureIngress(t, f)("openwa", m.Payload) {
		t.Fatal("image not admitted")
	}
	return n
}

func assertMentionLink(t *testing.T, original, linked nativeCall) {
	t.Helper()
	var before, after []models.MessageEntity
	if json.Unmarshal([]byte(original.Entities), &before) != nil || json.Unmarshal([]byte(linked.Entities), &after) != nil {
		t.Fatal("missing entities")
	}
	changed := false
	for i, e := range before {
		if e.Type == models.MessageEntityTypeTextMention && e.User != nil && e.User.ID == 200 {
			before[i].Type, before[i].User, before[i].URL = models.MessageEntityTypeTextLink, nil, "https://t.me/alice_bot"
			changed = true
		}
	}
	if !changed || !reflect.DeepEqual(before, after) {
		t.Fatal("incorrect entity substitution", before, after)
	}
	original.Entities = linked.Entities
	if !reflect.DeepEqual(original, linked) {
		t.Fatal("changed more than the native bot mention")
	}
}

func TestRestrictedNativePhotoPreservesUploadAndSender(t *testing.T) {
	n := captionFixture(t, "😀 Hello @12025550123")
	r := n.f.dispatch(t, "ow:caption", "wa")
	if r.State != delivery.Done {
		t.Fatal(r)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.calls) != 2 || n.calls[0].Method != "sendPhoto" || n.calls[1].Method != "sendPhoto" || n.calls[0].Bot != "201" || !bytes.Equal(n.calls[0].Body, n.data) || n.reads != 1 {
		t.Fatal("unexpected sends", n.calls, n.reads)
	}
	assertMentionLink(t, n.calls[0], n.calls[1])
	if len(n.mentionChecks) != 1 || n.mentionChecks[0] != (nativeMentionCheck{"master", -200, 200}) {
		t.Fatal(n.mentionChecks)
	}
	var discarded, linked, mapped int
	if err := n.f.store.pool.QueryRow(t.Context(), `
        SELECT count(*) FILTER (WHERE state='discarded' AND effect_key LIKE '%:packet:0'),
               count(*) FILTER (WHERE state='done' AND effect_key LIKE '%:packet:0:mention-link'),
               (SELECT count(*) FROM message_mappings WHERE whatsapp_message_id='caption' AND telegram_message_id=2002 AND bot_id='201')
        FROM effects WHERE job_id=$1`, r.JobID).Scan(&discarded, &linked, &mapped); err != nil || discarded != 1 || linked != 1 || mapped != 1 {
		t.Fatal(discarded, linked, mapped, err)
	}
}

func TestRestrictedSavedDocumentReviewResumesQueue(t *testing.T) {
	n := captionFixture(t, "😀 Hello @12025550123")
	n.refusePhotoFormat = true
	n.failMethod, n.failDescription = "sendDocument", "fixture document refusal"
	f := n.f
	first := f.dispatch(t, "ow:caption", "wa")
	if first.State != delivery.Failed {
		t.Fatal(first)
	}
	// Same state as the pre-upgrade failure: the upload was discarded and the
	// document is frozen but unconfirmed. A retry must start at that document.
	var original []byte
	if err := f.store.pool.QueryRow(t.Context(), `SELECT request FROM effects WHERE job_id=$1 AND state='pending' AND effect_key LIKE '%:packet:0:original'`, first.JobID).Scan(&original); err != nil {
		t.Fatal(err)
	}
	next := sourceEvent(t, "after-caption", mentionGroup, map[string]any{"author": mentionBob, "isGroup": true})
	if !fixtureIngress(t, f)("openwa", next.Payload) {
		t.Fatal("next message not admitted")
	}
	if _, err := f.store.ClaimKinds(t.Context(), time.Minute, []string{"wa"}); !errors.Is(err, delivery.ErrNoJob) {
		t.Fatal("next message was not held", err)
	}
	n.mu.Lock()
	n.data = []byte("source changed")
	n.failDescription = restrictedMention
	n.mu.Unlock()
	if err := f.store.Review(t.Context(), first.JobID, true, false); err != nil {
		t.Fatal(err)
	}
	if r := f.dispatch(t, "ow:caption", "wa"); r.State != delivery.Done {
		t.Fatal(r)
	}
	if r := f.dispatch(t, next.Dedup, "wa"); r.State != delivery.Done {
		t.Fatal(r)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.reads != 1 || len(n.calls) != 4 || n.calls[0].Method != "sendPhoto" || n.calls[1].Method != "sendDocument" || !reflect.DeepEqual(n.calls[1], n.calls[2]) {
		t.Fatal(n.reads, n.calls)
	}
	assertMentionLink(t, n.calls[2], n.calls[3])
	var discarded, retained, linked, mapped int
	if err := f.store.pool.QueryRow(t.Context(), `
        SELECT count(*) FILTER(WHERE state='discarded'),
               count(*) FILTER(WHERE state='discarded' AND request=$2::jsonb),
               count(*) FILTER(WHERE state='done' AND effect_key LIKE '%:original:mention-link'),
               (SELECT count(*) FROM message_mappings WHERE whatsapp_message_id='caption' AND telegram_message_id=2004)
        FROM effects WHERE job_id=$1`, first.JobID, original).Scan(&discarded, &retained, &linked, &mapped); err != nil || discarded != 2 || retained != 1 || linked != 1 || mapped != 1 {
		t.Fatal(discarded, retained, linked, mapped, err)
	}
}

func TestRestrictedPhotoRequiresVerifiedDefinitiveRefusal(t *testing.T) {
	for _, tc := range []struct {
		name          string
		want          delivery.State
		sends, checks int
	}{
		{"renamed bot", delivery.Failed, 1, 1},
		{"no native mention", delivery.Failed, 1, 0},
		{"rate limited", delivery.Pending, 1, 0},
		{"unknown upload", delivery.Uncertain, 1, 0},
		{"unknown link", delivery.Uncertain, 2, 1},
		{"rejected link", delivery.Failed, 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caption := "Hi @12025550123"
			if tc.name == "no native mention" {
				caption = "Just text"
			}
			n := captionFixture(t, caption)
			switch tc.name {
			case "renamed bot":
				n.mentionUsername = "changed_bot"
			case "rate limited":
				n.failCode = 429
			case "unknown upload":
				n.dropMethod = "sendPhoto"
			case "unknown link":
				n.dropMentionLinks = true
			case "rejected link", "no native mention":
				n.failOnlyNativeMentions = false
			}
			r := n.f.dispatch(t, "ow:caption", "wa")
			if r.State != tc.want {
				t.Fatal(r)
			}
			n.mu.Lock()
			defer n.mu.Unlock()
			if len(n.calls) != tc.sends || len(n.mentionChecks) != tc.checks || n.calls[len(n.calls)-1].Method != "sendPhoto" {
				t.Fatal(n.calls, n.mentionChecks)
			}
			if tc.want == delivery.Uncertain {
				if err := n.f.store.Review(t.Context(), r.JobID, true, false); !errors.Is(err, delivery.ErrUncertain) {
					t.Fatal("retry without evidence", err)
				}
			}
			var discarded, variants, mappings int
			if err := n.f.store.pool.QueryRow(t.Context(), `
                SELECT count(*) FILTER(WHERE state='discarded'), count(*) FILTER(WHERE effect_key LIKE '%:mention-link'),
                       (SELECT count(*) FROM message_mappings WHERE whatsapp_message_id='caption')
                FROM effects WHERE job_id=$1`, r.JobID).Scan(&discarded, &variants, &mappings); err != nil || discarded != tc.sends-1 || variants != tc.sends-1 || mappings != 0 {
				t.Fatal(discarded, variants, mappings, err)
			}
		})
	}
}

func TestRestrictedOverflowLabelIsIndependentOfDocument(t *testing.T) {
	n := captionFixture(t, strings.Repeat("x", 960)+" @12025550123")
	n.refusePhotoFormat = true
	n.failMethod = "sendMessage"
	if r := n.f.dispatch(t, "ow:caption", "wa"); r.State != delivery.Done {
		t.Fatal(r)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.calls) != 4 || n.calls[0].Method != "sendPhoto" || n.calls[1].Method != "sendMessage" || n.calls[3].Method != "sendDocument" || !bytes.Equal(n.data, n.calls[3].Body) {
		t.Fatal(n.calls)
	}
	assertMentionLink(t, n.calls[1], n.calls[2])
	var links, copies int
	if err := n.f.store.pool.QueryRow(t.Context(), `
        SELECT count(*) FILTER(WHERE effect_key LIKE '%:original-label:mention-link' AND state='done'),
               (SELECT count(*) FROM message_mappings WHERE whatsapp_message_id='caption') FROM effects`).Scan(&links, &copies); err != nil || links != 1 || copies != 2 {
		t.Fatal(links, copies, err)
	}
}

func TestRestrictedHistoryPhotoReusesFrozenLinkAfterRateLimit(t *testing.T) {
	h := newHistoryFixture(t)
	prepareMentions(t, h.f)
	n := newNativeFixture(t, h.f)
	wireNativeHistory(t, h, n)
	h.batch.Store([]sdk.ChatHistoryMessage{{ID: "photo", ChatID: "peer@g.us", Author: mentionBob, Type: sdk.MsgImage, Body: "Hi @12025550123", MentionedIDs: []string{mentionAlice}, Timestamp: 1700000000, Media: &sdk.ChatHistoryMedia{Mimetype: "image/png"}}})
	n.failMethod, n.failCode, n.failDescription, n.failOnlyNativeMentions = "sendPhoto", 400, restrictedMention, true
	n.linkFailure = 429
	ids := fetchNativeHistory(t, h, "all")
	if len(ids) != 1 {
		t.Fatal(ids)
	}
	if r := h.f.run(t, ids[0], "history-message", h.service.Item); r.State != delivery.Pending {
		t.Fatal(r)
	}
	n.mu.Lock()
	n.linkFailure = 0
	n.mentionUsername = "renamed_bot"
	n.data = []byte("changed")
	n.mu.Unlock()
	h.failure.Store(true)
	if _, err := h.f.store.pool.Exec(t.Context(), "UPDATE jobs SET due=now() WHERE id=$1", ids[0]); err != nil {
		t.Fatal(err)
	}
	if r := h.f.run(t, ids[0], "history-message", h.service.Item); r.State != delivery.Done {
		t.Fatal(r)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if h.reads.Load() != 1 || n.reads != 1 || len(n.mentionChecks) != 1 || len(n.calls) != 4 || n.calls[0].Method != "sendMessage" || n.calls[1].Method != "sendPhoto" || n.calls[1].Thread != 44 || !reflect.DeepEqual(n.calls[2], n.calls[3]) {
		t.Fatal("refetched source, repeated heading, or changed the frozen upload", n.calls, n.mentionChecks)
	}
	assertMentionLink(t, n.calls[1], n.calls[2])
}
