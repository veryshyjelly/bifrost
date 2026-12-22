package devicestore

import (
	"bytes"
	"context"
	"testing"
	"time"

	wm "go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func testProtocol(t *testing.T, ctx context.Context, b *Inbox, s *Session) {
	group := types.NewJID("12345", types.GroupServer)
	lid := types.NewJID("222", types.HiddenUserServer)
	info := types.MessageInfo{ID: "distribution", Timestamp: time.Now().UTC().Truncate(time.Second), MessageSource: types.MessageSource{Chat: group, IsGroup: true, Sender: types.NewJID("12025550123", types.DefaultUserServer), SenderAlt: lid}}
	// Synthetic standalone SDK distribution, no real device data.
	wire := append([]byte{0x33, 8, 7, 16, 3, 26, 32}, bytes.Repeat([]byte{6}, 32)...)
	wire = append(wire, 34, 33, 5)
	wire = append(wire, bytes.Repeat([]byte{9}, 32)...)
	sk := &waE2E.SenderKeyDistributionMessage{GroupID: proto.String(group.String()), AxolotlSenderKeyDistributionMessage: wire}
	m := &waE2E.Message{SenderKeyDistributionMessage: sk, MessageContextInfo: &waE2E.MessageContextInfo{DeviceListMetadata: &waE2E.DeviceListMetadata{}, DeviceListMetadataVersion: proto.Int32(2)}}
	e := &events.Message{Info: info, Message: m, RawMessage: m}
	reject := func(kind string) {
		t.Helper()
		if standaloneDistribution(kind, e) {
			t.Fatal("accepted invalid distribution")
		}
	}
	reject("skmsg")
	e.Info.IsGroup = false
	reject("msg")
	e.Info = info
	sk.GroupID = proto.String("other@g.us")
	reject("msg")
	sk.GroupID = proto.String(group.String())
	m.Conversation = proto.String("chat")
	reject("msg")
	m.Conversation = nil
	m.MessageContextInfo.MessageSecret = []byte{1}
	reject("msg")
	m.MessageContextInfo.MessageSecret = nil
	if err := b.prepareProtocol(ctx, s.Device); err != nil {
		t.Fatal(err)
	}
	stage := func(h byte) {
		t.Helper()
		payload, err := proto.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		envelope := wm.EventBufferEnvelope{Type: "pkmsg", Version: 2, Info: info}
		if err = b.DoDecryptionTxn(ctx, func(tx context.Context) error {
			return b.stage(tx, [32]byte{h}, record{Envelope: envelope, Padded: append(payload, 1)})
		}); err != nil {
			t.Fatal(err)
		}
	}
	handoff := func(want bool) {
		t.Helper()
		done, err := b.Handoff(ctx, func(context.Context, *events.Message) error { t.Fatal("entered chat admission"); return ErrEvidence })
		if done != want || err != nil {
			t.Fatal("handoff", done, err)
		}
	}
	savedInfo, savedMessage := info, m
	info = types.MessageInfo{ID: "peer-request", Category: "peer", Timestamp: info.Timestamp, MessageSource: types.MessageSource{Sender: b.self.ToNonAD(), Chat: b.self.ToNonAD(), IsFromMe: true}}
	m = &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_APP_STATE_SYNC_KEY_REQUEST.Enum(), AppStateSyncKeyRequest: &waE2E.AppStateSyncKeyRequest{KeyIDs: []*waE2E.AppStateSyncKeyId{{KeyID: []byte{1}}}}}, MessageContextInfo: &waE2E.MessageContextInfo{}}
	request := &events.Message{Info: info, Message: m, RawMessage: m}
	if !b.peerRequest(request) {
		t.Fatal("own request rejected")
	}
	request.Info.Sender = lid
	if b.peerRequest(request) {
		t.Fatal("foreign sender accepted")
	}
	request.Info = info
	m.Conversation = proto.String("mixed")
	if b.peerRequest(request) {
		t.Fatal("mixed request accepted")
	}
	m.Conversation = nil
	stage(119)
	handoff(false)
	if err := b.ClearBufferedEventPlaintext(ctx, [32]byte{119}); err != nil {
		t.Fatal(err)
	}
	handoff(true)
	info, m = savedInfo, savedMessage
	stage(61)
	handoff(false)
	// Simulate restart between decryption and SDK protocol dispatch.
	if err := b.prepareProtocol(ctx, s.Device); err != nil {
		t.Fatal(err)
	}
	read := func() []byte {
		t.Helper()
		v, err := s.Device.SenderKeys.GetSenderKey(ctx, group.String(), lid.SignalAddress().String())
		if err != nil || len(v) == 0 {
			t.Fatal("missing SDK session", err)
		}
		return v
	}
	original := read()
	if err := b.prepareProtocol(ctx, s.Device); err != nil {
		t.Fatal("replayed completed SDK work", err)
	}
	handoff(true)
	if err := wm.RestoreBufferedDistribution(ctx, s.Device.SenderKeys, wm.EventBufferEnvelope{Type: "pkmsg", Version: 2, Info: info}, m); err == nil || !bytes.Equal(original, read()) {
		t.Fatal("replaced SDK session")
	}
	info.Edit = types.EditAttributeMessageEdit
	e.Info = info
	reject("pkmsg")
	r := record{Envelope: wm.EventBufferEnvelope{Type: "pkmsg", Version: 2, Info: info}}
	if !r.completedSetup(e) || r.Envelope.Info.Edit == "" || e.Info.Edit == "" {
		t.Fatal("completed setup projection")
	}
	m.Conversation = proto.String("mixed")
	if r.completedSetup(e) {
		t.Fatal("discarded application content")
	}
	m.Conversation = nil
	stage(62)
	handoff(false)
	if err := b.ClearBufferedEventPlaintext(ctx, [32]byte{62}); err != nil {
		t.Fatal(err)
	}
	handoff(true)
	if !bytes.Equal(original, read()) {
		t.Fatal("changed SDK session")
	}
	info.Edit = ""
	e.Info = info

	m.MessageContextInfo.MessageSecret = bytes.Repeat([]byte{5}, 32)
	m.Conversation = proto.String("ordinary")
	stage(63)
	handoff(false)
	if err := b.ClearBufferedEventPlaintext(ctx, [32]byte{63}); err != nil {
		t.Fatal(err)
	}
	admit := func(_ context.Context, event *events.Message) error {
		if event.RawMessage != event.Message || event.Message.SenderKeyDistributionMessage != nil || !proto.Equal(event.Message.ExtendedTextMessage, m.ExtendedTextMessage) || event.Message.GetConversation() != m.GetConversation() {
			t.Fatal("lost or mixed content")
		}
		return nil
	}
	if done, err := b.Handoff(ctx, admit); !done || err != nil {
		t.Fatal(done, err)
	}
	info.ID = "mention"
	m.Conversation = nil
	m.ExtendedTextMessage = &waE2E.ExtendedTextMessage{Text: proto.String("hello"), ContextInfo: &waE2E.ContextInfo{MentionedJID: []string{lid.String()}}}
	stage(64)
	if err := b.prepareProtocol(ctx, s.Device); err != nil {
		t.Fatal(err)
	}
	secret, _, err := s.Device.MsgSecrets.GetMessageSecret(ctx, group, info.Sender, info.ID)
	if err != nil || !bytes.Equal(secret, m.MessageContextInfo.MessageSecret) || !bytes.Equal(original, read()) {
		t.Fatal("incorrect SDK recovery", err)
	}
	if done, err := b.Handoff(ctx, func(context.Context, *events.Message) error { return ErrEvidence }); done || err == nil {
		t.Fatal("lost retry")
	}
	if err := b.prepareProtocol(ctx, s.Device); err != nil {
		t.Fatal(err)
	}
	if done, err := b.Handoff(ctx, admit); !done || err != nil {
		t.Fatal(done, err)
	}
	handoff(false)

	// A reaction can accompany setup without a message secret. It must
	// wait for the SDK, never use text recovery and never become setup-only.
	info.ID = "reaction"
	m.MessageContextInfo.MessageSecret = nil
	m.ExtendedTextMessage = nil
	m.ReactionMessage = &waE2E.ReactionMessage{Text: proto.String("👍")}
	stage(65)
	handoff(false)
	if err := b.prepareProtocol(ctx, s.Device); err != nil {
		t.Fatal(err)
	}
	if done, err := b.Handoff(ctx, func(context.Context, *events.Message) error { t.Fatal("premature admission"); return nil }); done || err == nil {
		t.Fatal("missing marker guard")
	}
	if err := b.ClearBufferedEventPlaintext(ctx, [32]byte{65}); err != nil {
		t.Fatal(err)
	}
	if done, err := b.Handoff(ctx, func(_ context.Context, e *events.Message) error {
		if e.RawMessage != e.Message || e.Message.SenderKeyDistributionMessage != nil || !proto.Equal(e.Message.ReactionMessage, m.ReactionMessage) || !proto.Equal(e.Message.MessageContextInfo, m.MessageContextInfo) {
			t.Fatal("reaction changed")
		}
		return nil
	}); !done || err != nil {
		t.Fatal(done, err)
	}
	handoff(false)

	m.ReactionMessage = nil
	m.ViewOnceMessageV2 = &waE2E.FutureProofMessage{Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{}}}
	stage(66)
	handoff(false)
	if err := b.ClearBufferedEventPlaintext(ctx, [32]byte{66}); err != nil {
		t.Fatal(err)
	}
	if done, err := b.Handoff(ctx, func(_ context.Context, e *events.Message) error {
		if !e.IsViewOnce || !e.IsViewOnceV2 || e.RawMessage.SenderKeyDistributionMessage != nil || e.Message.ImageMessage == nil {
			t.Fatal("wrapper flags lost")
		}
		return nil
	}); !done || err != nil {
		t.Fatal(done, err)
	}
}
