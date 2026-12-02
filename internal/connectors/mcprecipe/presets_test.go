package mcprecipe

// Every ready trigger of the catalog runs on a fixture of its service's answer, shaped as the service's
// docs (and, for YouTrack and Twenty, a live answer of 28.11.2026) give it: the recipe finds things with an id, the
// fields it names, and its params fill in.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/scriptbox"
)

// presetFixtures are the answers by tool name (or "GET <path start>"), as the services give them.
var presetFixtures = map[string]string{
	"search_issues":                           `{"issuesPage":[{"id":"HRN-1831","url":"https://tracker.example.com/issue/HRN-1831","summary":"Audit","project":"HRN","reporter":"se","updatedAt":"2026-11-28 01:47:51","customFields":{"Type":"Feature","State":"Testing","Assignee":"se"}}],"hasNextPage":false}`,
	"GET /issues":                             `[{"idReadable":"HRN-1","summary":"First","updated":1795830379251,"updater":{"login":"se"},"project":{"shortName":"HRN"}}]`,
	"searchJiraIssuesUsingJql":                `{"issues":[{"id":"10001","key":"PRJ-1","fields":{"summary":"Fix login","status":{"name":"In Progress"},"updated":"2026-11-27T10:00:00.000+0300","reporter":{"displayName":"Ann"},"project":{"key":"PRJ"}}}],"isLast":true}`,
	"list_issues":                             `{"issues":[{"id":"a1b2","identifier":"ENG-12","title":"Ship it","url":"https://linear.app/x/issue/ENG-12","updatedAt":"2026-11-27T10:00:00.000Z","status":"In Progress","team":"Engineering"}]}`,
	"list_notifications":                      `[{"id":"1001","reason":"mention","unread":true,"updated_at":"2026-11-27T10:00:00Z","subject":{"title":"Fix race","type":"PullRequest","url":"https://api.github.com/repos/o/r/pulls/1"},"repository":{"full_name":"o/r"}}]`,
	"search_pull_requests":                    `{"total_count":1,"items":[{"id":2001,"number":5,"title":"Add presets","html_url":"https://github.com/o/r/pull/5","updated_at":"2026-11-27T10:00:00Z","user":{"login":"bob"}}]}`,
	"search_issues@github":                    `{"total_count":1,"items":[{"id":3001,"number":7,"title":"Bug","html_url":"https://github.com/o/r/issues/7","updated_at":"2026-11-27T10:00:00Z","state":"open","user":{"login":"amy"}}]}`,
	"list_messages":                           `{"messages":[{"id":"18c1","threadId":"18c0"}],"resultSizeEstimate":1}`,
	"list_events":                             `{"kind":"calendar#events","items":[{"id":"ev1","status":"confirmed","summary":"Standup","htmlLink":"https://calendar.google.com/event?eid=1","updated":"2026-11-27T10:00:00.000Z","organizer":{"email":"a@example.com"},"start":{"dateTime":"2026-11-28T10:00:00+03:00"}}]}`,
	"conversations_history":                   "MsgID,UserID,UserName,RealName,Channel,ThreadTs,Text,Time,Reactions,Cursor\n1732700000.000100,U1,ann,Ann,#general,,\"Hello, team\",2026-11-27T10:00:00Z,,\n",
	"conversations_search_messages":           "MsgID,UserID,UserName,RealName,Channel,ThreadTs,Text,Time\n1732700000.000200,U2,bob,Bob,#dev,,@me look,2026-11-27T10:00:00Z\n",
	"GET /users/me/teams/T1/channels":         `[{"id":"ch1","display_name":"Town Square","last_post_at":1732700000000}]`,
	"GET /users/me/teams/T1/channels/members": `[{"channel_id":"ch1","mention_count":2}]`,
	"GET /channels/ch1/posts":                 `{"order":["p1"],"posts":{"p1":{"id":"p1","create_at":1732700000000,"user_id":"u1","message":"hi","root_id":""}}}`,
	"get_channel_posts":                       `{"order":["p1"],"posts":{"p1":{"id":"p1","create_at":1732700000000,"user_id":"u1","message":"hi","root_id":""}}}`,
	"notion-search":                           `{"results":[{"id":"pg1","title":"Roadmap","url":"https://www.notion.so/pg1","timestamp":"2026-11-27T10:00:00.000Z"}],"type":"workspace_search"}`,
	"GET /opportunities":                      `{"data":{"opportunities":[{"id":"o1","name":"Deal","stage":"NEW","amount":{"amountMicros":1000000,"currencyCode":"RUB"},"createdAt":"2026-11-27T10:00:00.000Z"}]},"totalCount":1}`,
	"GET /tasks":                              `{"data":{"tasks":[{"id":"t1","title":"Call","status":"TODO","assigneeId":"m1","createdAt":"2026-11-27T10:00:00.000Z"}]}}`,
	"GET /people":                             `{"data":{"people":[{"id":"pe1","name":{"firstName":"Ann","lastName":""},"emails":{"primaryEmail":"ann@example.com"},"createdAt":"2026-11-27T10:00:00.000Z"}]}}`,
	"find_many_opportunities":                 `{"success":true,"result":{"records":[{"id":"o1","name":"Project","stage":"REGULAR","amount":{"amountMicros":1429312120000,"currencyCode":"RUB"},"createdAt":"2026-10-23T17:25:22.442Z","updatedAt":"2026-11-28T01:45:21.480Z"}],"count":"829","hasNextPage":true}}`,
	"find_many_tasks":                         `{"success":true,"result":{"records":[{"id":"t1","title":"Write a welcome","status":"DONE","assigneeId":"m1","createdAt":"2026-11-20T07:16:24.410Z","updatedAt":"2026-11-20T09:45:08.725Z"}]}}`,
	"find_many_people":                        `{"success":true,"result":{"records":[{"id":"pe1","name":{"firstName":"temafab","lastName":""},"emails":{"primaryEmail":"t@example.com"},"createdAt":"2026-11-27T01:45:08.652Z"}]}}`,
	"GET /search_by_date":                     `{"hits":[{"objectID":"42","title":"MCP everywhere","url":"https://example.com/mcp","author":"pg","created_at":"2026-11-27T10:00:00.000Z","points":12,"num_comments":3}]}`,
	"GET /works":                              `{"meta":{"count":1},"results":[{"id":"https://openalex.org/W1","display_name":"A study of MCP","doi":"https://doi.org/10.1/x","publication_date":"2026-11-20","publication_year":2026,"type":"article"}]}`,
	"GET /payments":                           `{"type":"list","items":[{"id":"2d1f","status":"succeeded","paid":true,"amount":{"value":"990.00","currency":"RUB"},"description":"Order 7","created_at":"2026-11-27T10:00:00.000Z","payment_method":{"type":"bank_card"}}]}`,
	"GET /refunds":                            `{"type":"list","items":[{"id":"r1","payment_id":"2d1f","status":"succeeded","amount":{"value":"990.00","currency":"RUB"},"description":"Return","created_at":"2026-11-27T11:00:00.000Z"}]}`,
	"GET /v1/statement":                       `{"operations":[{"operationId":"op1","operationDate":"2026-11-27T10:00:00Z","typeOfOperation":"Credit","operationAmount":1500,"payPurpose":"Оплата по счёту 12","counterParty":{"name":"ООО Ромашка","inn":"7700000000"}}]}`,
}

type fixtureMCP struct {
	entry string // the catalog id: tools named alike at two services (search_issues) answer by it
	api   bool
	asked []string
}

func (f *fixtureMCP) List() ([]mcpconn.Server, error) {
	t := mcpconn.HTTP
	if f.api {
		t = mcpconn.API
	}
	return []mcpconn.Server{{ID: "s1", Slug: "svc", Name: "Svc", Transport: t}}, nil
}

func (f *fixtureMCP) ToolSpecs(context.Context, string) ([]mcpconn.ToolSpec, error) {
	var out []mcpconn.ToolSpec
	for k := range presetFixtures {
		out = append(out, mcpconn.ToolSpec{Name: strings.Split(k, "@")[0], Annotations: &mcpconn.ToolAnnotations{ReadOnlyHint: yes()}})
	}
	return append(out, mcpconn.ToolSpec{Name: "execute_tool"}), nil
}

func (f *fixtureMCP) answer(key string) (string, bool) {
	if s, ok := presetFixtures[key+"@"+f.entry]; ok {
		return s, true
	}
	s, ok := presetFixtures[key]
	return s, ok
}

func (f *fixtureMCP) CallTool(_ context.Context, _, tool string, args json.RawMessage) (json.RawMessage, error) {
	f.asked = append(f.asked, tool+" "+string(args))
	if tool == "learn_tools" {
		var a struct {
			ToolNames []string `json:"toolNames"`
		}
		_ = json.Unmarshal(args, &a)
		var tools []map[string]any
		for _, n := range a.ToolNames {
			if _, ok := presetFixtures[n]; ok {
				tools = append(tools, map[string]any{"name": n, "inputSchema": map[string]any{"type": "object"}})
			}
		}
		s, _ := json.Marshal(map[string]any{"tools": tools, "notFound": []string{}})
		b, _ := json.Marshal(map[string]any{"content": []map[string]any{{"type": "text", "text": string(s)}}})
		return b, nil
	}
	if tool == "execute_tool" {
		var a struct {
			ToolName string `json:"toolName"`
		}
		_ = json.Unmarshal(args, &a)
		tool = a.ToolName
	}
	s, ok := f.answer(tool)
	if !ok {
		return json.RawMessage(`{"isError":true,"content":[{"type":"text","text":"no such tool"}]}`), nil
	}
	b, _ := json.Marshal(map[string]any{"content": []map[string]any{{"type": "text", "text": s}}})
	return b, nil
}

func (f *fixtureMCP) CallAPI(_ context.Context, _ string, in mcpconn.APIRequest) (mcpconn.APIAnswer, error) {
	f.asked = append(f.asked, "GET "+in.Path)
	if s, ok := f.answer("GET " + in.Path); ok {
		return mcpconn.APIAnswer{Status: 200, Body: []byte(s)}, nil
	}
	return mcpconn.APIAnswer{Status: 404, Body: []byte(`{"error":"not found"}`)}, nil
}

// presetParams are the values a test fills a preset's form with.
var presetParams = map[string]string{"project": "HRN", "site": "example.atlassian.net", "team": "ENG", "target": "o/r",
	"calendar": "primary", "channel": "#general", "me": "@me", "team_id": "T1", "channel_id": "ch1", "query": "roadmap", "account": "40702810000000000001"}

func TestEveryReadyTriggerRunsOnItsFixture(t *testing.T) {
	n := 0
	for entry, presets := range mcpconn.AllPresets() {
		for _, p := range presets {
			if p.Webhook != nil {
				continue
			}
			t.Run(entry+"/"+p.ID, func(t *testing.T) {
				given := map[string]string{}
				for _, f := range p.Params {
					if !f.Secret {
						given[f.Name] = presetParams[f.Name]
					}
				}
				raw, err := p.FillRecipe(given)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(raw), "{{param:") {
					t.Fatalf("a param is left: %s", raw)
				}
				var r Recipe
				if err := json.Unmarshal(raw, &r); err != nil {
					t.Fatal(err)
				}
				if err := r.check(); err != nil {
					t.Fatalf("check: %v", connectors.Say(err))
				}
				if r.Script != "" && !scriptbox.Available() {
					t.Skip("no node or no Landlock here")
				}
				f := &fixtureMCP{entry: strings.Split(entry, "@")[0], api: r.Path != ""}
				Service = f
				defer func() { Service = nil }()
				got, err := Try(context.Background(), "svc", r, p.Unmarked)
				if err != nil {
					t.Fatalf("try: %v (asked %v)", connectors.Say(err), f.asked)
				}
				if len(got) == 0 || got[0].ID == "" {
					t.Fatalf("found nothing (asked %v)", f.asked)
				}
				if r.Title != "" && got[0].Title == "" {
					t.Fatalf("no title at %q: %+v", r.Title, got[0])
				}
			})
			n++
		}
	}
	if n < 25 {
		t.Fatalf("only %d recipes among the ready triggers", n)
	}
}

func TestCursorFallbackOnTheFirstPoll(t *testing.T) {
	got := withCursor(map[string]any{"updated_min": "{{cursor|24h}}"}, "")
	if s, _ := got["updated_min"].(string); !strings.HasSuffix(s, "Z") || len(s) < 20 {
		t.Fatalf("first poll: %v", got)
	}
	got = withCursor(map[string]any{"updated_min": "{{cursor|24h}}"}, "2026-11-27T10:00:00Z")
	if got["updated_min"] != "2026-11-27T10:00:00Z" {
		t.Fatalf("later poll: %v", got)
	}
}

func TestItemsAlternatives(t *testing.T) {
	var body any
	_ = json.Unmarshal([]byte(`{"data":{"issues":[{"id":1}]}}`), &body)
	if l, ok := pickItems(body, "issues|data.issues").([]any); !ok || len(l) != 1 {
		t.Fatal("the second place is not found")
	}
	_ = json.Unmarshal([]byte(`[{"id":1}]`), &body)
	if l, ok := pickItems(body, "|notifications").([]any); !ok || len(l) != 1 {
		t.Fatal("the answer itself is not taken")
	}
}
