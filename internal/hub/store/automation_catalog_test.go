package store

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

// Exercise the actual upgrade path, including an installation which still
// has to run 0117, the version before reply consent, and the previous release.
func TestAutomationCatalogUpgrade(t *testing.T) {
	for _, last := range []int{116, 152, 153} {
		t.Run(fmt.Sprint(last), func(t *testing.T) {
			t.Run("sqlite", func(t *testing.T) {
				verifyAutomationCatalog(t, "sqlite://"+filepath.Join(t.TempDir(), "upgrade.db"), "", last)
			})
			t.Run("postgres", func(t *testing.T) {
				dsn := envURL(t, "HUB_TEST_POSTGRES_URL")
				_, schema := freshSchema(t, dsn)
				verifyAutomationCatalog(t, dsn, schema, last)
			})
		})
	}
}

func verifyAutomationCatalog(t *testing.T, dsn, schema string, last int) {
	t.Helper()
	ctx := context.Background()
	options := Options{Schema: schema, Check: CheckStrict, Last: last}
	db, err := OpenWith(ctx, dsn, options)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users (id,email,name,created_at) VALUES
 ('on','pilot@example.com','Pilot',1),('off','other@example.com','Other',2),('new','third@example.com','Default',3)`)
	exec(`INSERT INTO rollout_switches(feature,person_email,enabled,updated_at) VALUES
 ('hub-dot','pilot@example.com',1,5),('hub-dot','other@example.com',0,6)`)
	exec(`INSERT INTO automation_rules(id,owner_id,name,trigger,prompt_template,model,routine,state,enabled,created_at,updated_at,fail_streak,paused_reason,gate_checks,gate_wakes) VALUES
 ('pilot','on','Digest','{"source":"signal"}','previous task','sonnet','{}','kept',1,11,12,0,NULL,5,1),
 ('disabled','off','Digest','{"source":"signal"}','private','auto','{"context":"continue","chatId":"tab-past"}','cursor',0,11,12,3,'review',7,2),
 ('filter','off','Gate','{"source":"mail"}','read orders','auto','{"gate":{"command":"read"}}','seen',1,11,12,0,NULL,32,0),
 ('event','new','Digest','{"source":"signal"}','answer','auto','{"delivery":{"when":"never"}}','last',1,11,12,0,NULL,0,0),
 ('ordinary','off','Plain','{}','outside','auto',NULL,NULL,1,11,12,0,NULL,0,0),
 ('metis_brief_evening_off','off','Evening','{}','system','auto','{}',NULL,0,11,12,0,NULL,0,0)`)
	exec(`INSERT INTO automation_runs(id,rule_id,fingerprint,status,event_payload,created_at,outcome,result,conversation_id) VALUES
 ('old','disabled','slot-old','done','{}',15,'failed','{"error":"needs review"}','chat-old'),
 ('pending','event','event:1','queued','{"seq":1}',18,NULL,NULL,NULL),
 ('in-flight','pilot','manual:1','running','{}',19,NULL,NULL,'active-chat')`)
	if last >= 117 {
		// Both a complete mapping and a partially populated mirror are present.
		exec(`INSERT INTO dot_watch_items(id,user_id,kind,title,source_kind,status,created_at,updated_at,routine_state) VALUES
   ('dw_routine_pilot','on','routine','Existing','own','active',1,10,'kept'),
   ('dw_routine_filter','off','routine','Gate','own','active',1,10,'seen'),
   ('dw_routine_collision','on','routine','Other account','own','done',1,10,'other data')`)
		exec(`INSERT INTO dot_routines(rule_id,item_id,source,instruction,settings)
   VALUES ('pilot','dw_routine_pilot','{}','keep original','{}')`)
		exec(`INSERT INTO automation_rules(id,owner_id,name,trigger,prompt_template,routine,enabled,created_at,updated_at)
   VALUES ('collision','off','Collision','{}','must not cross owners','{}',1,11,12)`)
	}
	if last >= 153 {
		exec(`INSERT INTO automation_reply_consents(rule_id,owner_id,revision,granted_at) VALUES ('event','new','revision-a',123)`)
		exec(`INSERT INTO automation_reply_outbox(effect_key,run_id,rule_id,owner_id,revision,granted_at,created_at,changed_at,status,receipt)
 VALUES ('delivery-key','old','disabled','off','old-rev',5,9,10,'unconfirmed','')`)
	}
	db.Close()
	options.Last = 0
	if schema != "" {
		parallelOpen(t, 3, dsn, options)
	}
	db, err = OpenWith(ctx, dsn, options)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	expect := func(sql string, n int) {
		t.Helper()
		var count int
		if err := db.QueryRow(ctx, sql).Scan(&count); err != nil || count != n {
			t.Fatalf("got %d, want %d, %v: %s", count, n, err, sql)
		}
	}
	check := func() {
		t.Helper()
		expect("SELECT COUNT(*) FROM dot_routines", 4)
		expect(`SELECT COUNT(*) FROM dot_routines r JOIN automation_rules a ON r.rule_id=a.id JOIN dot_watch_items i ON i.id=r.item_id
 WHERE a.owner_id=i.user_id AND a.id IN ('pilot','disabled','filter','event') AND i.routine_state=a.state
 AND ((a.enabled=1 AND i.status='active') OR (a.enabled=0 AND i.status='done'))`, 4)
		expect(`SELECT COUNT(*) FROM dot_routines r JOIN automation_rules a ON r.rule_id=a.id WHERE a.id IN ('disabled','filter','event')
 AND r.source=a.trigger AND r.settings=a.routine AND r.instruction=a.prompt_template AND a.updated_at=12`, 3)
		expect("SELECT COUNT(*) FROM automation_rules WHERE id='disabled' AND enabled=0 AND fail_streak=3 AND paused_reason='review' AND gate_checks=7 AND gate_wakes=2", 1)
		expect("SELECT COUNT(*) FROM automation_rules WHERE id='filter' AND gate_checks=32 AND gate_wakes=0", 1)
		expect("SELECT COUNT(*) FROM automation_runs", 3)
		expect(`SELECT COUNT(*) FROM automation_runs WHERE id='old' AND fingerprint='slot-old' AND conversation_id='chat-old' AND result='{"error":"needs review"}'`, 1)
		expect("SELECT COUNT(*) FROM automation_runs WHERE id='pending' AND status='queued' AND fingerprint='event:1'", 1)
		expect("SELECT COUNT(*) FROM automation_runs WHERE id='in-flight' AND status='running' AND conversation_id='active-chat'", 1)
		expect("SELECT COUNT(*) FROM dot_worker_runs", 0)
		expect("SELECT COUNT(*) FROM schema_migrations WHERE version=154", 1)
		if last >= 117 {
			expect("SELECT COUNT(*) FROM dot_routines WHERE instruction='keep original'", 1)
			expect("SELECT COUNT(*) FROM dot_watch_items WHERE id='dw_routine_collision' AND user_id='on' AND routine_state='other data'", 1)
		}
		if last >= 153 {
			expect("SELECT COUNT(*) FROM automation_reply_consents WHERE revision='revision-a' AND owner_id='new'", 1)
			expect("SELECT COUNT(*) FROM automation_reply_outbox WHERE effect_key='delivery-key' AND status='unconfirmed'", 1)
		} else {
			expect("SELECT COUNT(*) FROM automation_reply_consents", 0)
			expect("SELECT COUNT(*) FROM automation_reply_outbox", 0)
		}
	}
	check()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	check()
}
