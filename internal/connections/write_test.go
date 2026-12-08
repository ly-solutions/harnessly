package connections

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTestHTTP(srv *httptest.Server) *HTTP {
	return NewHTTP(srv.Client().Transport)
}

func strPtr(s string) *string { return &s }

func TestGitHubWrite(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		calls = append(calls, r.Method+" "+r.URL.Path+" "+string(raw))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/repos/ly-solutions/harnessly/issues":
			_, _ = w.Write([]byte(`{"id":101,"number":42,"title":"Routine env","body":"Details","state":"open","html_url":"https://github.com/ly-solutions/harnessly/issues/42","repository_url":"https://api.github.com/repos/ly-solutions/harnessly","labels":[{"name":"bug"}]}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/ly-solutions/harnessly/issues/42":
			_, _ = w.Write([]byte(`{"id":101,"number":42,"title":"Updated","body":"Details","state":"closed","html_url":"https://github.com/ly-solutions/harnessly/issues/42","repository_url":"https://api.github.com/repos/ly-solutions/harnessly"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/ly-solutions/harnessly/issues/42/comments":
			_, _ = w.Write([]byte(`{"id":9,"body":"Fixed","created_at":"2026-12-03T10:00:00Z","user":{"login":"ada","name":"Ada"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := ProviderOf(GitHub).Open(Conn{Kind: GitHub, BaseURL: "https://github.com", APIURL: srv.URL, Deployment: Cloud}, Credentials{FieldToken: "ghp_x"}, newTestHTTP(srv)).(IssueWriter)
	ctx := context.Background()

	created, err := cl.CreateIssue(ctx, IssueCreate{Project: "ly-solutions/harnessly", Title: "Routine env", Description: "Details", Labels: []string{"bug"}})
	if err != nil || created.Key != "ly-solutions/harnessly#42" || created.Title != "Routine env" {
		t.Fatalf("create: %+v, %v", created, err)
	}
	updated, err := cl.UpdateIssue(ctx, "ly-solutions/harnessly#42", IssueUpdate{Title: strPtr("Updated"), Status: strPtr("closed")})
	if err != nil || updated.Status.Category != Done || updated.Title != "Updated" {
		t.Fatalf("update: %+v, %v", updated, err)
	}
	cm, err := cl.CommentIssue(ctx, "ly-solutions/harnessly#42", "Fixed")
	if err != nil || cm.ID != "9" || cm.Text != "Fixed" {
		t.Fatalf("comment: %+v, %v", cm, err)
	}
	if len(calls) != 3 {
		t.Fatalf("calls: %v", calls)
	}
}

func TestGitLabAndGiteaWrite(t *testing.T) {
	glSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.RawPath == "/api/v4/projects/team%2Fapp/issues":
			_, _ = w.Write([]byte(`{"id":1,"iid":7,"title":"GL","state":"opened","web_url":"https://gl/team/app/-/issues/7","references":{"full":"team/app#7"}}`))
		case r.Method == http.MethodPut && r.URL.RawPath == "/api/v4/projects/team%2Fapp/issues/7":
			_, _ = w.Write([]byte(`{"id":1,"iid":7,"title":"GL2","state":"closed","web_url":"https://gl/team/app/-/issues/7","references":{"full":"team/app#7"}}`))
		case r.Method == http.MethodPost && r.URL.RawPath == "/api/v4/projects/team%2Fapp/issues/7/notes":
			_, _ = w.Write([]byte(`{"id":55,"body":"note","created_at":"2026-12-03T10:00:00Z"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer glSrv.Close()
	gl := ProviderOf(GitLab).Open(Conn{Kind: GitLab, BaseURL: glSrv.URL}, Credentials{FieldToken: "glpat"}, newTestHTTP(glSrv)).(IssueWriter)
	ctx := context.Background()
	if iss, err := gl.CreateIssue(ctx, IssueCreate{Project: "team/app", Title: "GL"}); err != nil || iss.Key != "team/app#7" {
		t.Fatalf("gitlab create: %+v %v", iss, err)
	}
	if iss, err := gl.UpdateIssue(ctx, "team/app#7", IssueUpdate{Title: strPtr("GL2"), Status: strPtr("closed")}); err != nil || iss.Status.Category != Done {
		t.Fatalf("gitlab update: %+v %v", iss, err)
	}
	if cm, err := gl.CommentIssue(ctx, "team/app#7", "note"); err != nil || cm.ID != "55" {
		t.Fatalf("gitlab comment: %+v %v", cm, err)
	}

	gtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/repos/o/r/issues":
			_, _ = w.Write([]byte(`{"number":3,"title":"GT","state":"open","html_url":"https://gt/o/r/issues/3"}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/repos/o/r/issues/3":
			_, _ = w.Write([]byte(`{"number":3,"title":"GT2","state":"closed","html_url":"https://gt/o/r/issues/3"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/repos/o/r/issues/3/comments":
			_, _ = w.Write([]byte(`{"id":8,"body":"hi","created_at":"2026-12-03T10:00:00Z"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer gtSrv.Close()
	gt := ProviderOf(Gitea).Open(Conn{Kind: Gitea, BaseURL: gtSrv.URL}, Credentials{FieldToken: "tok"}, newTestHTTP(gtSrv)).(IssueWriter)
	if iss, err := gt.CreateIssue(ctx, IssueCreate{Project: "o/r", Title: "GT"}); err != nil || iss.Key != "o/r#3" {
		t.Fatalf("gitea create: %+v %v", iss, err)
	}
	if iss, err := gt.UpdateIssue(ctx, "o/r#3", IssueUpdate{Status: strPtr("closed")}); err != nil || iss.Status.Category != Done {
		t.Fatalf("gitea update: %+v %v", iss, err)
	}
	if cm, err := gt.CommentIssue(ctx, "o/r#3", "hi"); err != nil || cm.ID != "8" {
		t.Fatalf("gitea comment: %+v %v", cm, err)
	}
}

func TestJiraYouTrackLinearRedmineYandexWrite(t *testing.T) {
	ctx := context.Background()

	// Jira Cloud (ADF + transitions)
	jiraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/issue":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			fields := body["fields"].(map[string]any)
			if fields["description"].(map[string]any)["type"] != "doc" {
				t.Errorf("expected ADF doc on Cloud, got %+v", fields["description"])
			}
			_, _ = w.Write([]byte(`{"id":"100","key":"ENG-5"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/issue/ENG-5":
			_, _ = w.Write([]byte(`{"id":"100","key":"ENG-5","fields":{"summary":"Jira task","status":{"name":"Done","statusCategory":{"key":"done"}}}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/rest/api/3/issue/ENG-5":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/issue/ENG-5/transitions":
			_, _ = w.Write([]byte(`{"transitions":[{"id":"31","name":"Done","to":{"name":"Done"}}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/issue/ENG-5/transitions":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/issue/ENG-5/comment":
			_, _ = w.Write([]byte(`{"id":"77","created":"2026-12-03T10:00:00.000+0000"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer jiraSrv.Close()
	jira := ProviderOf(Jira).Open(Conn{Kind: Jira, BaseURL: jiraSrv.URL, Deployment: Cloud}, Credentials{FieldEmail: "a@b", FieldToken: "t"}, newTestHTTP(jiraSrv)).(IssueWriter)
	if iss, err := jira.CreateIssue(ctx, IssueCreate{Project: "ENG", Title: "Jira task", Description: "Line 1"}); err != nil || iss.Key != "ENG-5" {
		t.Fatalf("jira create: %+v %v", iss, err)
	}
	if iss, err := jira.UpdateIssue(ctx, "ENG-5", IssueUpdate{Title: strPtr("New"), Status: strPtr("Done")}); err != nil || iss.Key != "ENG-5" {
		t.Fatalf("jira update: %+v %v", iss, err)
	}
	if cm, err := jira.CommentIssue(ctx, "ENG-5", "hello"); err != nil || cm.ID != "77" {
		t.Fatalf("jira comment: %+v %v", cm, err)
	}

	// YouTrack
	ytSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/admin/projects":
			_, _ = w.Write([]byte(`[{"id":"0-1","shortName":"HRN","name":"Harnessly"}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/issues":
			_, _ = w.Write([]byte(`{"id":"2-1","idReadable":"HRN-99","summary":"YT","project":{"shortName":"HRN"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/issues/HRN-99":
			_, _ = w.Write([]byte(`{"id":"2-1","idReadable":"HRN-99","summary":"YT2","project":{"shortName":"HRN"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/commands":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/HRN-99":
			_, _ = w.Write([]byte(`{"id":"2-1","idReadable":"HRN-99","summary":"YT2","project":{"shortName":"HRN"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/issues/HRN-99/comments":
			_, _ = w.Write([]byte(`{"id":"4-1","text":"done","created":1764756000000}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ytSrv.Close()
	yt := ProviderOf(YouTrack).Open(Conn{Kind: YouTrack, BaseURL: ytSrv.URL}, Credentials{FieldToken: "perm:x"}, newTestHTTP(ytSrv)).(IssueWriter)
	if iss, err := yt.CreateIssue(ctx, IssueCreate{Project: "HRN", Title: "YT"}); err != nil || iss.Key != "HRN-99" {
		t.Fatalf("youtrack create: %+v %v", iss, err)
	}
	if iss, err := yt.UpdateIssue(ctx, "HRN-99", IssueUpdate{Title: strPtr("YT2"), Status: strPtr("Done")}); err != nil || iss.Title != "YT2" {
		t.Fatalf("youtrack update: %+v %v", iss, err)
	}
	if cm, err := yt.CommentIssue(ctx, "HRN-99", "done"); err != nil || cm.ID != "4-1" {
		t.Fatalf("youtrack comment: %+v %v", cm, err)
	}

	// Linear
	linSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query string `json:"query"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(body.Query, "teams(first: 100)"):
			_, _ = w.Write([]byte(`{"data":{"teams":{"nodes":[{"id":"t1","key":"LIN","name":"Core"}]}}}`))
		case strings.Contains(body.Query, "issueCreate"):
			_, _ = w.Write([]byte(`{"data":{"issueCreate":{"success":true,"issue":{"id":"i1","identifier":"LIN-1","title":"L1","url":"https://linear.app/x/issue/LIN-1"}}}}`))
		case strings.Contains(body.Query, "states"):
			_, _ = w.Write([]byte(`{"data":{"issue":{"id":"i1","team":{"states":{"nodes":[{"id":"s2","name":"Done"}]}}}}}`))
		case strings.Contains(body.Query, "issueUpdate"):
			_, _ = w.Write([]byte(`{"data":{"issueUpdate":{"success":true,"issue":{"id":"i1","identifier":"LIN-1","title":"L2","url":"https://linear.app/x/issue/LIN-1","state":{"name":"Done","type":"completed"}}}}}`))
		case strings.Contains(body.Query, "commentCreate"):
			_, _ = w.Write([]byte(`{"data":{"commentCreate":{"comment":{"id":"c1","body":"yo","createdAt":"2026-12-03T10:00:00Z"}}}}`))
		case strings.Contains(body.Query, "issue(id:"):
			_, _ = w.Write([]byte(`{"data":{"issue":{"id":"i1"}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer linSrv.Close()
	lin := ProviderOf(Linear).Open(Conn{Kind: Linear, APIURL: linSrv.URL}, Credentials{FieldToken: "lin_api_x"}, newTestHTTP(linSrv)).(IssueWriter)
	if iss, err := lin.CreateIssue(ctx, IssueCreate{Project: "LIN", Title: "L1"}); err != nil || iss.Key != "LIN-1" {
		t.Fatalf("linear create: %+v %v", iss, err)
	}
	if iss, err := lin.UpdateIssue(ctx, "LIN-1", IssueUpdate{Title: strPtr("L2"), Status: strPtr("Done")}); err != nil || iss.Status.Category != Done {
		t.Fatalf("linear update: %+v %v", iss, err)
	}
	if cm, err := lin.CommentIssue(ctx, "LIN-1", "yo"); err != nil || cm.ID != "c1" {
		t.Fatalf("linear comment: %+v %v", cm, err)
	}

	// Redmine
	rmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/issue_statuses.json":
			_, _ = w.Write([]byte(`{"issue_statuses":[{"id":5,"name":"Closed","is_closed":true}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/issues.json":
			_, _ = w.Write([]byte(`{"issue":{"id":12,"subject":"RM","status":{"id":1,"name":"New"}}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/issues/12.json":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/issues/12.json":
			_, _ = w.Write([]byte(`{"issue":{"id":12,"subject":"RM2","status":{"id":5,"name":"Closed"}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer rmSrv.Close()
	rm := ProviderOf(Redmine).Open(Conn{Kind: Redmine, BaseURL: rmSrv.URL, Method: "api-key"}, Credentials{FieldToken: "k"}, newTestHTTP(rmSrv)).(IssueWriter)
	if iss, err := rm.CreateIssue(ctx, IssueCreate{Project: "demo", Title: "RM"}); err != nil || iss.Key != "12" {
		t.Fatalf("redmine create: %+v %v", iss, err)
	}
	if iss, err := rm.UpdateIssue(ctx, "12", IssueUpdate{Title: strPtr("RM2"), Status: strPtr("Closed")}); err != nil || iss.Status.Category != Done {
		t.Fatalf("redmine update: %+v %v", iss, err)
	}
	if cm, err := rm.CommentIssue(ctx, "12", "noted"); err != nil || cm.Text != "noted" {
		t.Fatalf("redmine comment: %+v %v", cm, err)
	}

	// Yandex Tracker
	yaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v2/issues":
			_, _ = w.Write([]byte(`{"id":"1","key":"OPS-7","summary":"YA","status":{"key":"open","display":"Open"}}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/v2/issues/OPS-7":
			_, _ = w.Write([]byte(`{"id":"1","key":"OPS-7","summary":"YA2","status":{"key":"open","display":"Open"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v2/issues/OPS-7/transitions":
			_, _ = w.Write([]byte(`[{"id":"close","display":"Close","to":{"key":"closed","display":"Closed"}}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/v2/issues/OPS-7/transitions/close/_execute":
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodGet && r.URL.Path == "/v2/issues/OPS-7":
			_, _ = w.Write([]byte(`{"id":"1","key":"OPS-7","summary":"YA2","status":{"key":"closed","display":"Closed"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v2/issues/OPS-7/comments":
			_, _ = w.Write([]byte(`{"id":3,"text":"ok","createdAt":"2026-12-03T10:00:00Z"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer yaSrv.Close()
	ya := ProviderOf(YandexTracker).Open(Conn{Kind: YandexTracker, BaseURL: "https://tracker.yandex.ru", APIURL: yaSrv.URL}, Credentials{FieldToken: "t", FieldOrg: "1"}, newTestHTTP(yaSrv)).(IssueWriter)
	if iss, err := ya.CreateIssue(ctx, IssueCreate{Project: "OPS", Title: "YA"}); err != nil || iss.Key != "OPS-7" {
		t.Fatalf("yandex create: %+v %v", iss, err)
	}
	if iss, err := ya.UpdateIssue(ctx, "OPS-7", IssueUpdate{Title: strPtr("YA2"), Status: strPtr("Closed")}); err != nil || iss.Status.Category != Done {
		t.Fatalf("yandex update: %+v %v", iss, err)
	}
	if cm, err := ya.CommentIssue(ctx, "OPS-7", "ok"); err != nil || cm.ID != "3" {
		t.Fatalf("yandex comment: %+v %v", cm, err)
	}
}

func TestAllWikisWrite(t *testing.T) {
	ctx := context.Background()

	// Confluence
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/content":
			_, _ = w.Write([]byte(`{"id":"10","type":"page","title":"Doc","space":{"key":"ENG"},"body":{"storage":{"value":"<p>Hi</p>"}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content/10":
			_, _ = w.Write([]byte(`{"id":"10","type":"page","title":"Doc","version":{"number":1},"body":{"storage":{"value":"<p>Hi</p>"}}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/rest/api/content/10":
			_, _ = w.Write([]byte(`{"id":"10","type":"page","title":"Doc2","space":{"key":"ENG"},"body":{"storage":{"value":"<p>Updated</p>"}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer cfSrv.Close()
	cf := ProviderOf(Confluence).Open(Conn{Kind: Confluence, BaseURL: cfSrv.URL}, Credentials{FieldToken: "tok"}, newTestHTTP(cfSrv)).(PageWriter)
	if pg, err := cf.CreatePage(ctx, PageCreate{Space: "ENG", Title: "Doc", Body: "Hi"}); err != nil || pg.ID != "10" {
		t.Fatalf("confluence create: %+v %v", pg, err)
	}
	if pg, err := cf.UpdatePage(ctx, "10", PageUpdate{Title: strPtr("Doc2"), Body: strPtr("Updated")}); err != nil || pg.Title != "Doc2" {
		t.Fatalf("confluence update: %+v %v", pg, err)
	}

	// Notion
	const ntID = "12345678-1234-1234-1234-1234567890ab"
	ntSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/pages":
			_, _ = w.Write([]byte(`{"id":"` + ntID + `","url":"https://notion.so/` + ntID + `","properties":{"title":{"type":"title","title":[{"plain_text":"N1"}]}}}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/pages/"+ntID:
			_, _ = w.Write([]byte(`{"id":"` + ntID + `"}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/blocks/"+ntID+"/children":
			_, _ = w.Write([]byte(`{"results":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/pages/"+ntID:
			_, _ = w.Write([]byte(`{"id":"` + ntID + `","url":"https://notion.so/` + ntID + `","properties":{"title":{"type":"title","title":[{"plain_text":"N2"}]}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/blocks/"+ntID+"/children":
			_, _ = w.Write([]byte(`{"results":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ntSrv.Close()
	nt := ProviderOf(Notion).Open(Conn{Kind: Notion, APIURL: ntSrv.URL}, Credentials{FieldToken: "ntn"}, newTestHTTP(ntSrv)).(PageWriter)
	if pg, err := nt.CreatePage(ctx, PageCreate{Parent: "parent-id", Title: "N1", Body: "Hello"}); err != nil || pg.ID != ntID {
		t.Fatalf("notion create: %+v %v", pg, err)
	}
	if pg, err := nt.UpdatePage(ctx, ntID, PageUpdate{Title: strPtr("N2"), Body: strPtr("More")}); err != nil || pg.Title != "N2" {
		t.Fatalf("notion update: %+v %v", pg, err)
	}

	// Outline
	olSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/documents.create":
			_, _ = w.Write([]byte(`{"data":{"id":"d1","title":"O1","text":"Body","url":"/doc/o1"}}`))
		case "/api/documents.update":
			_, _ = w.Write([]byte(`{"data":{"id":"d1","title":"O2","text":"Body2","url":"/doc/o1"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer olSrv.Close()
	ol := ProviderOf(Outline).Open(Conn{Kind: Outline, BaseURL: olSrv.URL}, Credentials{FieldToken: "ol"}, newTestHTTP(olSrv)).(PageWriter)
	if pg, err := ol.CreatePage(ctx, PageCreate{Space: "col1", Title: "O1", Body: "Body"}); err != nil || pg.ID != "d1" {
		t.Fatalf("outline create: %+v %v", pg, err)
	}
	if pg, err := ol.UpdatePage(ctx, "d1", PageUpdate{Title: strPtr("O2"), Body: strPtr("Body2")}); err != nil || pg.Title != "O2" {
		t.Fatalf("outline update: %+v %v", pg, err)
	}

	// BookStack
	bsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/pages":
			_, _ = w.Write([]byte(`{"id":5,"name":"B1","markdown":"Body"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/pages/5":
			_, _ = w.Write([]byte(`{"id":5,"name":"B2","markdown":"Body2"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer bsSrv.Close()
	bs := ProviderOf(BookStack).Open(Conn{Kind: BookStack, BaseURL: bsSrv.URL}, Credentials{FieldTokenID: "id", FieldToken: "sec"}, newTestHTTP(bsSrv)).(PageWriter)
	if pg, err := bs.CreatePage(ctx, PageCreate{Space: "1", Title: "B1", Body: "Body"}); err != nil || pg.ID != "5" {
		t.Fatalf("bookstack create: %+v %v", pg, err)
	}
	if pg, err := bs.UpdatePage(ctx, "5", PageUpdate{Title: strPtr("B2"), Body: strPtr("Body2")}); err != nil || pg.Title != "B2" {
		t.Fatalf("bookstack update: %+v %v", pg, err)
	}

	// MediaWiki
	mwSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"query":{"tokens":{"csrftoken":"csrf+\\"}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"edit":{"result":"Success","title":"Runbook"}}`))
	}))
	defer mwSrv.Close()
	mw := ProviderOf(MediaWiki).Open(Conn{Kind: MediaWiki, BaseURL: mwSrv.URL, APIURL: mwSrv.URL + "/api.php", Method: "pat"}, Credentials{FieldToken: "tok"}, newTestHTTP(mwSrv)).(PageWriter)
	if pg, err := mw.CreatePage(ctx, PageCreate{Title: "Runbook", Body: "== Steps =="}); err != nil || pg.Title != "Runbook" {
		t.Fatalf("mediawiki create: %+v %v", pg, err)
	}
	if pg, err := mw.UpdatePage(ctx, "Runbook", PageUpdate{Body: strPtr("== New ==")}); err != nil || pg.Body != "== New ==" {
		t.Fatalf("mediawiki update: %+v %v", pg, err)
	}

	// Wiki.js
	wjSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query string `json:"query"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(body.Query, "create("):
			_, _ = w.Write([]byte(`{"data":{"pages":{"create":{"responseResult":{"succeeded":true},"page":{"id":9,"path":"runbook","locale":"en","title":"Runbook"}}}}}`))
		case strings.Contains(body.Query, "single(id:"):
			_, _ = w.Write([]byte(`{"data":{"pages":{"single":{"id":9,"path":"runbook","locale":"en","title":"Runbook","content":"old"}}}}`))
		case strings.Contains(body.Query, "update(id:"):
			_, _ = w.Write([]byte(`{"data":{"pages":{"update":{"responseResult":{"succeeded":true},"page":{"id":9,"path":"runbook","locale":"en","title":"Runbook 2"}}}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer wjSrv.Close()
	wj := ProviderOf(WikiJS).Open(Conn{Kind: WikiJS, BaseURL: wjSrv.URL}, Credentials{FieldToken: "tok"}, newTestHTTP(wjSrv)).(PageWriter)
	if pg, err := wj.CreatePage(ctx, PageCreate{Space: "en", Title: "Runbook", Body: "hi"}); err != nil || pg.ID != "9" {
		t.Fatalf("wikijs create: %+v %v", pg, err)
	}
	if pg, err := wj.UpdatePage(ctx, "9", PageUpdate{Title: strPtr("Runbook 2"), Body: strPtr("new")}); err != nil || pg.Title != "Runbook 2" {
		t.Fatalf("wikijs update: %+v %v", pg, err)
	}
}

func TestServiceToolsIncludeWrites(t *testing.T) {
	s := &Service{}
	trackerTools := s.Tools(Conn{Capabilities: []Capability{Issues}})
	if len(trackerTools) != 6 {
		t.Fatalf("expected 6 tracker tools (3 read + 3 write), got %d", len(trackerTools))
	}
	reads, writes := 0, 0
	for _, tl := range trackerTools {
		if tl.ReadOnly {
			reads++
		} else {
			writes++
		}
	}
	if reads != 3 || writes != 3 {
		t.Fatalf("expected 3 reads and 3 writes, got %d/%d", reads, writes)
	}
	wikiTools := s.Tools(Conn{Capabilities: []Capability{Pages}})
	if len(wikiTools) != 4 {
		t.Fatalf("expected 4 wiki tools (2 read + 2 write), got %d", len(wikiTools))
	}
}

// HRN's State cannot be empty and has no default: YouTrack refuses an issue without it (400 «State is required»),
// which the CLI showed as «the service did not answer». The create sends the first open state and the asked type.
func TestYouTrackCreateFillsRequiredFields(t *testing.T) {
	ctx := context.Background()
	var created map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/admin/projects":
			_, _ = w.Write([]byte(`[{"id":"0-1","shortName":"HRN","name":"Harnessly"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/admin/projects/0-1/customFields":
			_, _ = w.Write([]byte(`[
 {"$type":"StateProjectCustomField","canBeEmpty":false,"defaultValues":[],"field":{"name":"State","fieldType":{"isMultiValue":false}},
  "bundle":{"values":[{"name":"Done","isResolved":true},{"name":"New","isResolved":false},{"name":"In Progress","isResolved":false}]}},
 {"$type":"EnumProjectCustomField","canBeEmpty":false,"defaultValues":[],"field":{"name":"Type","fieldType":{"isMultiValue":false}},
  "bundle":{"values":[{"name":"Epic"},{"name":"Feature"}]}},
 {"$type":"EnumProjectCustomField","canBeEmpty":true,"defaultValues":[],"field":{"name":"Направление","fieldType":{"isMultiValue":false}},"bundle":{"values":[{"name":"Ядро"}]}},
 {"$type":"EnumProjectCustomField","canBeEmpty":false,"defaultValues":[{"name":"Normal"}],"field":{"name":"Priority","fieldType":{"isMultiValue":false}},"bundle":{"values":[{"name":"Normal"}]}}
]`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/issues":
			_ = json.NewDecoder(r.Body).Decode(&created)
			if created["customFields"] == nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"bad_request","error_description":"State is required"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"2-1","idReadable":"HRN-99","summary":"YT","project":{"shortName":"HRN"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/commands":
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/HRN-99":
			_, _ = w.Write([]byte(`{"id":"2-1","idReadable":"HRN-99","summary":"YT","project":{"shortName":"HRN"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	yt := ProviderOf(YouTrack).Open(Conn{Kind: YouTrack, BaseURL: srv.URL}, Credentials{FieldToken: "perm:x"}, newTestHTTP(srv)).(IssueWriter)
	if iss, err := yt.CreateIssue(ctx, IssueCreate{Project: "HRN", Title: "YT", Type: "Feature"}); err != nil || iss.Key != "HRN-99" {
		t.Fatalf("youtrack create: %+v %v", iss, err)
	}
	raw, _ := json.Marshal(created["customFields"])
	got := string(raw)
	for _, want := range []string{`"name":"State"`, `"value":{"name":"New"}`, `"name":"Type"`, `"value":{"name":"Feature"}`} {
		if !strings.Contains(got, want) {
			t.Fatalf("customFields %s lack %s", got, want)
		}
	}
	if strings.Contains(got, "Направление") || strings.Contains(got, "Priority") {
		t.Fatalf("an optional or defaulted field was sent: %s", got)
	}
}

func TestRejectionKeepsTheServiceReason(t *testing.T) {
	err := StatusErr(&Response{Status: http.StatusBadRequest, Body: []byte(`{"error":"bad_request","error_description":"State is required"}`)})
	if !errors.Is(err, ErrBadRequest) || errors.Is(err, ErrUnreachable) || Detail(err) != "State is required" {
		t.Fatalf("400 must be a bad request with the reason, got %v (%q)", err, Detail(err))
	}
	if Reason(err) != "bad-request" {
		t.Fatalf("reason %q", Reason(err))
	}
	if err := StatusErr(&Response{Status: http.StatusBadGateway, Body: []byte(`oops`)}); !errors.Is(err, ErrServiceResponse) {
		t.Fatalf("502 stays unreachable: %v", err)
	}
}
