package postgres

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/veryshyjelly/bifrost/internal/bridge"
	"github.com/veryshyjelly/bifrost/internal/delivery"
)

// Synthetic reference inputs. Keep the transport idempotency key distinct from
// the message ID: only the latter identifies the source across providers.
const parityMention = `{
 "sessionId":"fixture-session", "event":"message.received", "idempotencyKey":"incoming-1",
 "data":{"id":"message-1","chatId":"123@g.us","from":"123@g.us","type":"text",
 "author":"12025550124@c.us","isGroup":true,"contact":{"name":"Bob"},
 "body":"😀 Hi @12025550123", "mentionedIds":["12025550123@c.us"]}
}`
const parityMuted = `{
 "sessionId":"fixture-session", "event":"message.sent", "idempotencyKey":"outgoing-1",
 "data":{"id":"message-2","chatId":"123@g.us","fromMe":true,"isGroup":true,"type":"text","body":"Quiet"}
}`

const parityText = "Bob: 😀 Hi @Alice"
const parityEntities = `[
 {"type":"bold","offset":0,"length":3},
 {"type":"text_link","offset":0,"length":3,"url":"https://wa.me/12025550124"},
 {"type":"text_mention","offset":11,"length":6,"user":{"id":200,"is_bot":true,"first_name":"Alice","username":"alice_bot"}}
]`

func TestOpenWAProviderParity(t *testing.T) {
	for _, tc := range []struct {
		name, event, key    string
		muted, dropResponse bool
		want                delivery.State
	}{
		{name: "mention", event: parityMention, key: "ow:incoming-1", want: delivery.Done},
		{name: "lost response", event: parityMention, key: "ow:incoming-1", dropResponse: true, want: delivery.Uncertain},
		{name: "muted own message", event: parityMuted, key: "ow:outgoing-1", muted: true, want: delivery.Done},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := newNativeFixture(t, nil)
			f := n.f
			prepareMentions(t, f)
			// Match runtime_services.go: even plain text goes through native packets.
			opts := f.dispatchOptions
			opts.Extensions.Incoming = n.native.Incoming
			dispatcher, err := bridge.New(f.store, f.service, f.whatsapp, opts)
			if err != nil {
				t.Fatal(err)
			}
			f.dispatcher = dispatcher
			if tc.dropResponse {
				n.dropMethod = "sendMessage"
			}
			if tc.muted {
				if _, err := f.store.pool.Exec(t.Context(), "UPDATE bridge_routes SET mode='muted' WHERE whatsapp_chat=$1", mentionGroup); err != nil {
					t.Fatal(err)
				}
			}
			// Exclude only setup jobs, not any follow-up work from this event.
			var before int64
			if err := f.store.pool.QueryRow(t.Context(), "SELECT coalesce(max(id),0) FROM jobs").Scan(&before); err != nil {
				t.Fatal(err)
			}
			admit := fixtureIngress(t, f)
			if !admit("openwa", []byte(tc.event)) {
				t.Fatal("not admitted")
			}
			r := f.dispatch(t, tc.key, "wa")
			if r.State != tc.want {
				t.Fatal(r)
			}
			if admit("openwa", []byte(tc.event)) {
				t.Fatal("duplicate admitted")
			}
			var jobs, effects int
			var correct bool
			err = f.store.pool.QueryRow(t.Context(), `SELECT count(*), (SELECT count(*) FROM effects),
                bool_and(id=$2 AND account_id='fixture-account' AND kind='wa' AND stream='wa:123@g.us' AND state=$3)
                FROM jobs WHERE id>$1`, before, r.JobID, tc.want).Scan(&jobs, &effects, &correct)
			if err != nil || jobs != 1 || !correct {
				t.Fatalf("jobs=%d correct=%t: %v", jobs, correct, err)
			}
			calls := parityCalls(t, n)
			if tc.muted {
				if effects != 0 || len(calls) != 0 {
					t.Fatal("muted source produced work")
				}
				return
			}
			if effects != 1 || len(calls) != 1 {
				t.Fatalf("effects=%d calls=%d", effects, len(calls))
			}
			checkParityMention(t, calls[0])
			var receipt string
			err = f.store.pool.QueryRow(t.Context(), `SELECT effect_key='ow:incoming-1:native:packet:0' AND state=$2
                AND request->>'Kind'='text' AND request->'Target'='{"BotID":"master","ChatID":-200,"ThreadID":0}'::jsonb
                AND request->'Body'->>'text'=$3 AND request->'Body'->'entities'=$4::jsonb,
                coalesce(result->>'message_id','') FROM effects WHERE job_id=$1`, r.JobID, tc.want, parityText, parityEntities).Scan(&correct, &receipt)
			if err != nil || !correct {
				t.Fatalf("unexpected frozen effect: %v", err)
			}
			if tc.dropResponse && receipt != "" || !tc.dropResponse && receipt != "2001" {
				t.Fatalf("unexpected receipt %q", receipt)
			}
		})
	}
}

func parityCalls(t *testing.T, n *nativeFixture) []nativeCall {
	t.Helper()
	f := n.f
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reads.Load() != 0 || f.topics.Load() != 0 || f.sessionCalls.Load() != 0 || f.groupCalls.Load() != 0 || len(f.tgCalls) != 0 || len(f.waCalls) != 0 {
		t.Fatal("unexpected read, topic, identity lookup or alternate send")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.sends) != 0 || n.reads != 0 || n.fileReads != 0 || n.statusLists != 0 {
		t.Fatal("unexpected WhatsApp send, media fetch or Status listing")
	}
	return append([]nativeCall(nil), n.calls...)
}

func checkParityMention(t *testing.T, call nativeCall) {
	t.Helper()
	if call.Method != "sendMessage" || call.Bot != "master" || call.Chat != -200 || call.Thread != 0 || call.Text != parityText || call.Reply != "" {
		t.Fatalf("unexpected Telegram packet: %+v", call)
	}
	var got, want []map[string]any
	if err := json.Unmarshal([]byte(call.Entities), &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(parityEntities), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected entities: %s", call.Entities)
	}
}
