package postgres

import (
	"strings"
	"testing"
)

func TestDeliveredMediaRequiresAllReferences(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	hash := strings.Repeat("a", 64)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := s.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want bool) {
		t.Helper()
		got, err := s.DeliveredMediaHashes(ctx, "fixture-account", []string{hash})
		if err != nil || len(got) > 1 || len(got) == 1 && got[0] != hash || (len(got) == 1) != want {
			t.Fatalf("got %q %v, want eligible=%v", got, err, want)
		}
	}
	enqueue(t, s, "media", "one")
	exec(`INSERT INTO relay_plans(account_id,plan_key,job_id,direction,whatsapp_chat,payload,complete)
 SELECT account_id,'plan',id,'in','chat',jsonb_build_object('WhatsAppMessage','msg','BotID','bot','Message','{"type":"image"}'::jsonb,'PreparedKind','photo','Asset',jsonb_build_object('Hash',repeat('b',64)),'SourceAsset',jsonb_build_object('Hash',$1::text)),true FROM jobs`, hash)
	exec(`UPDATE jobs SET state='done',due=now()-interval '25 hours'`)
	check(false)
	exec(`INSERT INTO message_mappings(account_id,scope,telegram_chat_id,telegram_message_id,thread_id,bot_id,whatsapp_chat,whatsapp_message_id,direction,plan_key,receipt)
 VALUES('fixture-account','scope',-7,8,11,'bot','chat','msg','in','plan','{"message_id":8,"chat":{"id":-7},"photo":[{"file_id":"photo"}]}')`)
	check(true)
	exec(`INSERT INTO telegram_observations(account_id,scope,bot_id,chat_id,message_id,thread_id,kind,message_date,payload,deleted)
 VALUES('fixture-account','scope','bot',-7,8,11,'chat',1,'{}',true)`)
	check(false)
	exec(`UPDATE telegram_observations SET deleted=false,thread_id=12`)
	check(false)
	exec(`UPDATE telegram_observations SET thread_id=11`)
	check(true)
	exec(`INSERT INTO retired_topics(account_id,telegram_chat_id,thread_id,whatsapp_chat) VALUES('fixture-account',-7,11,'chat')`)
	check(false)
	exec(`DELETE FROM retired_topics`)
	check(true)
	exec(`UPDATE jobs SET due=now()`)
	check(false)
	exec(`UPDATE jobs SET due=now()-interval '25 hours'`)
	exec(`UPDATE message_mappings SET deleted=true`)
	check(false)
	exec(`UPDATE message_mappings SET deleted=false`)
	exec(`UPDATE relay_plans SET payload=jsonb_set(payload,'{Message,type}','"sticker"')`)
	check(false)
	exec(`UPDATE relay_plans SET payload=jsonb_set(payload,'{Message,type}','"image"')`)
	check(true)
	enqueue(t, s, "second", "two")
	exec(`INSERT INTO relay_plans(account_id,plan_key,job_id,direction,whatsapp_chat,payload)
 SELECT account_id,'second',id,'out','chat',jsonb_build_object('Packets',jsonb_build_array(jsonb_build_object('Fallback',jsonb_build_object('Asset',jsonb_build_object('Hash',$1::text))))) FROM jobs WHERE dedup='second'`, hash)
	check(false)
	exec(`UPDATE jobs SET state='uncertain' WHERE dedup='second'`)
	check(false)
}
