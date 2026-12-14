package whatsmeow

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"testing"

	hs "go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// No network. Reopen one SQL device, then introduce another device of the
// same account in the same schema. Neither a mapping nor a poll title is a key.
func TestInboxPollDeviceBoundary(t *testing.T) {
	ctx := t.Context()
	dsn, _ := probeSchema(t)
	first := inboundClient(t, dsn, true)
	pn := types.NewJID("12025550198", types.DefaultUserServer)
	lid := types.NewJID("789", types.HiddenUserServer)
	poll := types.MessageInfo{ID: "3EB0AABBCCDDEEFF", MessageSource: types.MessageSource{Chat: types.NewJID("123", types.GroupServer), IsGroup: true, Sender: pn}}
	options := []string{"A", " A "}
	creation := first.BuildPollCreation("fixture", options, 2)
	secret := creation.GetMessageContextInfo().GetMessageSecret()
	if len(secret) != 32 {
		t.Fatal("missing poll secret")
	}
	missing := func(c *Client, info types.MessageInfo) {
		t.Helper()
		m, err := c.BuildPollVote(ctx, &info, options)
		if !errors.Is(err, ErrOriginalMessageSecretNotFound) || m.GetPollUpdateMessage() != nil {
			t.Fatal("vote without scoped secret", err)
		}
	}
	missing(first, poll)
	first.storeMessageSecret(ctx, &poll, creation)
	msg, err := first.BuildPollVote(ctx, &poll, options)
	if err != nil {
		t.Fatal(err)
	}
	vote := &events.Message{Message: msg, Info: types.MessageInfo{ID: "vote", MessageSource: types.MessageSource{Chat: poll.Chat, IsGroup: true, IsFromMe: true, Sender: first.Store.GetJID()}}}
	check := func(c *Client, event *events.Message, choices []string) {
		t.Helper()
		got, err := c.DecryptPollVote(ctx, event)
		if err != nil || len(got.GetSelectedOptions()) != len(choices) {
			t.Fatal("selection count", err)
		}
		for i, s := range choices {
			h := sha256.Sum256([]byte(s))
			if !bytes.Equal(got.SelectedOptions[i], h[:]) {
				t.Fatal("changed option bytes")
			}
		}
	}
	restarted := inboundClient(t, dsn, false)
	check(restarted, vote, options)
	alternate := poll
	alternate.Sender = lid
	missing(restarted, alternate)
	if err = restarted.Store.LIDs.PutLIDMapping(ctx, lid, pn); err != nil {
		t.Fatal(err)
	}
	for _, choices := range [][]string{{options[1]}, nil} {
		m, err := restarted.BuildPollVote(ctx, &alternate, choices)
		if err != nil {
			t.Fatal(err)
		}
		key := m.GetPollUpdateMessage().GetPollCreationMessageKey()
		if key.GetParticipant() != lid.String() || key.GetID() != poll.ID || key.GetRemoteJID() != poll.Chat.String() {
			t.Fatal("changed poll target")
		}
		e := *vote
		e.Message = m
		e.Info.Sender = restarted.Store.GetLID()
		check(restarted, &e, choices)
	}
	foreign := poll
	foreign.Chat = types.NewJID("999", types.GroupServer)
	missing(restarted, foreign)
	changed := *vote
	changed.Message = proto.CloneOf(msg)
	changed.Message.PollUpdateMessage.Vote.EncPayload[0] ^= 1
	if got, err := restarted.DecryptPollVote(ctx, &changed); err == nil || got != nil {
		t.Fatal("accepted modified vote")
	}
	nextID := fixtureDeviceID()
	nextID.Device++
	replacement := inboundDevice(t, dsn, nextID, true)
	missing(replacement, poll)
	if got, err := replacement.DecryptPollVote(ctx, vote); !errors.Is(err, ErrOriginalMessageSecretNotFound) || got != nil {
		t.Fatal("unexpected replacement device secret", err)
	}
	// An old poll with its option texts but no history secret is insufficient.
	row := &waWeb.WebMessageInfo{Key: getKeyFromInfo(&poll), Message: proto.CloneOf(creation)}
	row.Message.MessageContextInfo = nil
	history := []*hs.Conversation{{ID: proto.String(poll.Chat.String()), Messages: []*hs.HistorySyncMsg{{Message: row}}}}
	replacement.storeHistoricalMessageSecrets(ctx, history)
	missing(replacement, poll)
	row.MessageSecret = secret
	replacement.storeHistoricalMessageSecrets(ctx, history)
	restored := inboundDevice(t, dsn, nextID, false)
	check(restored, vote, options)
	rebuilt, err := restored.BuildPollVote(ctx, &poll, options)
	if err != nil {
		t.Fatal(err)
	}
	replay := *vote
	replay.Message = rebuilt
	replay.Info.Sender = nextID
	check(first, &replay, options)
}
