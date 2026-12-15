package dot

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

func TestV14OwnReplyNeedsAnExactVerifiedPromise(t *testing.T) {
	for _, variant := range []string{"exact", "other account", "ambiguous", "no quote", "weak", "different key", "different parent", "foreign", "unlinked", "forwarded", "edited", "mismatched url"} {
		t.Run(variant, func(t *testing.T) {
			s, _, now, _ := setupDot(t)
			ctx := context.Background()
			s.d.Bus = eventbus.New(s.d.DB, nil, s.d.Now)
			s.d.Bus.SetContentKey([]byte("disposable-replies-only-123456789012345"))
			const promise = "Завтра пришлю сводку по рассылке"
			parent := eventbus.Event{Owner: "u1", Source: "telegram-account", Connection: "local", Thread: "tg:8", Actor: "Contact", Type: "chat.message", Ext: "8:20", Via: []string{eventbus.ViaConnector}, At: now.Add(-time.Minute), Content: promise}
			if variant == "mismatched url" {
				parent.URL = "https://example.org/message/20"
			}
			p, _, err := s.d.Bus.Append(ctx, parent)
			if err != nil {
				t.Fatal(err)
			}
			c := newCase(t, s, "Сводка по рассылке")
			fact := CaseFact{SourceRef: p.ID, SourceKind: "message", Text: promise, Quote: promise, Confidence: .9}
			if variant == "no quote" {
				fact.Quote = ""
			}
			if variant == "weak" {
				fact.Quote = "Совсем другой текст"
			}
			if variant == "mismatched url" {
				fact.SourceRef = p.URL
			}
			if _, err := s.AddCaseFact(ctx, "u1", c.ID, fact, "r-first"); err != nil {
				t.Fatal(err)
			}
			if variant == "ambiguous" {
				other := newCase(t, s, "Ещё один отчёт")
				if _, err := s.AddCaseFact(ctx, "u1", other.ID, fact, "r-other"); err != nil {
					t.Fatal(err)
				}
			}
			if variant == "unlinked" {
				if _, err := s.d.DB.Exec(ctx, `INSERT INTO dot_case_events (id,case_id,user_id,event_ref,run_id,removed_at,created_at) VALUES('ce',?,'u1',?,'prev',1,1)`, c.ID, p.ID); err != nil {
					t.Fatal(err)
				}
			}
			child := eventbus.Event{Owner: "u1", Source: "telegram-account", Connection: "local", Thread: "tg:8", Mine: true, Type: "chat.message", Ext: "8:21", Via: []string{eventbus.ViaConnector}, At: *now, Content: "Отправил", Facts: map[string]string{"msg": "21", "reply_to": "20"}}
			switch variant {
			case "foreign":
				child.Mine = false
			case "forwarded":
				child.Facts["forwarded"] = "true"
			case "other account":
				child.Connection = "second"
			case "different key":
				child.Content = "Это по QA-42"
			case "different parent":
				child.Facts["reply_to"] = "19"
			case "edited":
				child.Type = "chat.edited"
			}
			got, _, err := s.d.Bus.Append(ctx, child)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(busDeltaOf(got))
			r := WorkerRun{ID: "test-reply", UserID: "u1", TriggerKind: TriggerDelta, PromptContext: string(raw)}
			routes := s.routeCase(ctx, r)
			matched := len(routes) == 1 && !routes[0].soft && routes[0].caseID == c.ID
			if matched != (variant == "exact") {
				t.Fatalf("route %+v", routes)
			}
		})
	}
}
