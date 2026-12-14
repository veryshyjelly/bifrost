package whatsmeow

import (
	"testing"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// Compare exact aliases against independently known scoped records. Do not
// split a serialized key or guess a participant from the message ID.
type retainedTarget struct {
	account, serialized string
	info                types.MessageInfo
	original            *waE2E.Message
}

func matchRetained(rows []retainedTarget, account string, chat types.JID, id string) (*retainedTarget, error) {
	var found *retainedTarget
	for i := range rows {
		r := &rows[i]
		if r.account != account || r.info.Chat != chat || (r.info.ID != id && r.serialized != id) {
			continue
		}
		if found != nil || r.info.ID == "" || id == "" || r.info.Sender.IsEmpty() || r.original == nil {
			return nil, errEvidence
		}
		found = r
	}
	if found == nil {
		return nil, errEvidence
	}
	return found, nil
}

func TestInboxLegacyTargets(t *testing.T) {
	const id = "3EB0AABBCCDDEEFF"
	dm := types.NewJID("628111", types.DefaultUserServer)
	group := types.NewJID("120363000000000001", types.GroupServer)
	author := types.NewJID("628222", types.DefaultUserServer)
	lid := types.NewJID("789", types.HiddenUserServer)
	old := &waE2E.Message{Conversation: proto.String("fixture")}
	rows := []retainedTarget{
		{"one", "true_628111@c.us_" + id, types.MessageInfo{ID: id, MessageSource: types.MessageSource{Chat: dm, Sender: fixtureDeviceID().ToNonAD(), IsFromMe: true}}, old},
		{"one", "false_120363000000000001@g.us_" + id + "_628222@c.us", types.MessageInfo{ID: id, MessageSource: types.MessageSource{Chat: group, Sender: author, IsGroup: true}}, old},
		{"one", "false_789@lid_" + id, types.MessageInfo{ID: id, MessageSource: types.MessageSource{Chat: lid, Sender: lid}}, old},
	}
	dsn, _ := probeSchema(t)
	second := fixtureDeviceID()
	second.Device++
	for _, c := range []*Client{inboundClient(t, dsn, true), inboundDevice(t, dsn, second, true)} {
		for i := range rows {
			row := &rows[i]
			for _, alias := range []string{row.serialized, id} {
				got, err := matchRetained(rows, "one", row.info.Chat, alias)
				if err != nil || got != row {
					t.Fatal("wrong scoped target", err)
				}
				info := got.info
				want := &waCommon.MessageKey{ID: proto.String(id), RemoteJID: proto.String(info.Chat.String()), FromMe: proto.Bool(info.IsFromMe)}
				if info.IsGroup {
					want.Participant = proto.String(author.String())
				}
				reaction := c.BuildReaction(info.Chat, info.Sender, info.ID, "👍").GetReactionMessage()
				revoke := c.BuildRevoke(info.Chat, info.Sender, info.ID).GetProtocolMessage()
				if !proto.Equal(reaction.GetKey(), want) || revoke.GetType() != waE2E.ProtocolMessage_REVOKE || !proto.Equal(revoke.GetKey(), want) {
					t.Fatal("wrong reaction or revoke key")
				}
				if info.IsFromMe {
					edit := c.BuildEdit(info.Chat, info.ID, &waE2E.Message{Conversation: proto.String("changed")}).GetEditedMessage().GetMessage().GetProtocolMessage()
					if edit.GetType() != waE2E.ProtocolMessage_MESSAGE_EDIT || !proto.Equal(edit.GetKey(), want) {
						t.Fatal("wrong edit key")
					}
				}
				reply := &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("reply"), ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String(info.ID), Participant: proto.String(info.Sender.String()), QuotedMessage: proto.CloneOf(got.original)}}}
				wire, err := proto.Marshal(reply)
				if err != nil {
					t.Fatal(err)
				}
				var decoded waE2E.Message
				if err = proto.Unmarshal(wire, &decoded); err != nil {
					t.Fatal(err)
				}
				q := decoded.GetExtendedTextMessage().GetContextInfo()
				if q.GetStanzaID() != id || q.GetParticipant() != row.info.Sender.String() || !proto.Equal(q.GetQuotedMessage(), old) {
					t.Fatal("quote changed")
				}
			}
		}
	}
	refuse := func(account string, chat types.JID, alias string) {
		t.Helper()
		if got, err := matchRetained(rows, account, chat, alias); err == nil || got != nil {
			t.Fatal("unsafe target")
		}
	}
	refuse("other", group, id)
	refuse("one", group, rows[0].serialized)
	refuse("one", group, "false_120363000000000001@g.us_"+id)
	conflict := rows[1]
	conflict.info.Sender = lid
	conflict.serialized = "false_120363000000000001@g.us_" + id + "_789@lid"
	rows = append(rows, conflict)
	refuse("one", group, id)
}
