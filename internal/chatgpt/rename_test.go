package chatgpt

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRenameChatGPTAlongsideOtherPages(t *testing.T) {
	s := New(Config{Dir: t.TempDir(), Now: func() time.Time { return time.UnixMilli(1234) }})
	ch, err := s.CreateChat("example", "")
	if err != nil {
		t.Fatal(err)
	}
	const base = "/api/platform/chatgpt"
	guard := PageGuard("owner@example.com", func(r *http.Request) bool {
		return r.Header.Get("X-Test-Page") != ""
	}, func(r *http.Request) map[string]any {
		return map[string]any{"sub": r.Header.Get("X-Test-Page"), "level": r.Header.Get("X-Test-Level")}
	})
	h := s.Handler(base, guard)
	for method, path := range map[string]string{"GET": "/chats/events", "PATCH": "/chats/" + ch.ID} {
		for _, test := range []struct {
			sub, level, origin string
			status             int
		}{
			{"", "", "", http.StatusUnauthorized},
			{"another@example.com", "", "", http.StatusForbidden},
			{"owner@example.com", "view", "", http.StatusForbidden},
			{"owner@example.com", "", "https://other.example.org", http.StatusForbidden},
		} {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(method, base+path, nil)
			req.Header.Set("X-Test-Page", test.sub)
			req.Header.Set("X-Test-Level", test.level)
			req.Header.Set("Origin", test.origin)
			h.ServeHTTP(w, req)
			if w.Code != test.status || strings.Contains(w.Body.String(), "event:") {
				t.Fatalf("unguarded %s: %d", path, w.Code)
			}
		}
	}

	// Two independent subscribers. A disconnected page must leave the handler.
	ended := make(chan struct{}, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r)
		ended <- struct{}{}
	}))
	t.Cleanup(server.Close)
	connect := func() (read, disconnect func()) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		t.Cleanup(cancel)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+base+"/chats/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Test-Page", "OWNER@example.com")
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
			t.Fatalf("subscribe: %d, %s", resp.StatusCode, resp.Header.Get("Content-Type"))
		}
		sc := bufio.NewScanner(resp.Body)
		read = func() {
			t.Helper()
			for _, line := range []string{"event: changed", "data: {}", ""} {
				if !sc.Scan() || sc.Text() != line {
					t.Fatalf("expected %q, got %q (%v)", line, sc.Text(), sc.Err())
				}
			}
		}
		read() // initial invalidation also catches up after reconnect
		return read, func() {
			t.Helper()
			cancel()
			_ = resp.Body.Close()
			select {
			case <-ended:
			case <-time.After(2 * time.Second):
				t.Fatal("SSE handler still running after disconnect")
			}
		}
	}
	one, closeOne := connect()
	two, closeTwo := connect()
	patch := func(name string, status int) renameResult {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"title": name})
		req := httptest.NewRequest(http.MethodPatch, base+"/chats/"+ch.ID, strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-Page", "user")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("PATCH %d, want %d", w.Code, status)
		}
		var result renameResult
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	before := s.chats.changes()
	patch("   \n\t ", http.StatusBadRequest)
	select {
	case <-before:
		t.Fatal("refusal woke the readers")
	default:
	}
	got := patch("  Годовой\n отчёт    🧭 ", http.StatusOK)
	if !got.OK || got.ID != ch.ID || got.Title != "Годовой отчёт 🧭" || got.UpdatedAt <= ch.UpdatedAt {
		t.Fatalf("PATCH: %+v", got)
	}
	one()
	two()
	closeOne()
	before = s.chats.changes()
	if again := patch(" Годовой отчёт 🧭 ", http.StatusOK); again != got {
		t.Fatalf("idempotent rename changed version: %+v", again)
	}
	select {
	case <-before:
		t.Fatal("unchanged name woke the readers")
	default:
	}
	last := patch(strings.Repeat("🧭", 90), http.StatusOK)
	if last.Title != strings.Repeat("🧭", 80) || last.UpdatedAt <= got.UpdatedAt {
		t.Fatalf("canonical title: %+v", last)
	}
	two()
	closeTwo()
	_, closeThree := connect()
	closeThree()
	list := s.Chats()
	detail, _, err := s.Chat(ch.ID)
	if err != nil || len(list) != 1 || list[0].Title != last.Title || detail.Title != last.Title ||
		list[0].UpdatedAt != last.UpdatedAt || detail.UpdatedAt != last.UpdatedAt {
		t.Fatalf("list and detail diverged: %+v %+v %v", list, detail, err)
	}
	if draft, err := s.CreateChat("", ""); err != nil || draft.ID == ch.ID {
		t.Fatalf("named empty chat reused as a draft: %v", err)
	}
	again := New(Config{Dir: s.chats.dir})
	if saved, _, err := again.Chat(ch.ID); err != nil || saved.Title != last.Title || saved.UpdatedAt != last.UpdatedAt {
		t.Fatalf("after restart: %+v %v", saved, err)
	}
}

func TestRenameChatGPTFailedSaveDoesNotPublish(t *testing.T) {
	s := New(Config{Dir: t.TempDir()})
	ch, err := s.CreateChat("", "")
	if err != nil {
		t.Fatal(err)
	}
	before := s.chats.changes()
	s.chats.dir = s.chats.path(ch.ID) // an existing regular file cannot hold the chats folder
	if err := s.Rename(ch.ID, "not saved"); err == nil {
		t.Fatal("failed write accepted")
	}
	if current, _, err := s.Chat(ch.ID); err != nil || current.Title != "" || current.UpdatedAt != ch.UpdatedAt {
		t.Fatalf("failed write published in memory: %+v %v", current, err)
	}
	select {
	case <-before:
		t.Fatal("failed write woke the readers")
	default:
	}
}

func TestRenameChatGPTWhileAnswering(t *testing.T) {
	f := newFake(t)
	s, _ := newTestService(t, f)
	signIn(t, s, f)
	ch, err := s.CreateChat("example", "")
	if err != nil {
		t.Fatal(err)
	}
	first := s.chats.changes()
	f.respBody = streamOf("a", "b", "c")
	// Stop the local fake at the Responses endpoint so a rename lands during the answer.
	f.mu.Lock()
	func() {
		defer f.mu.Unlock()
		if _, err := s.Send(ch.ID, SendInput{Text: "Первое   сообщение"}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-first:
		default:
			t.Fatal("missing automatic name notification")
		}
		if c, running, err := s.Chat(ch.ID); err != nil || !running || c.Title != "Первое сообщение" {
			t.Fatalf("auto title %q, running=%v, err=%v", c.Title, running, err)
		}
		if err := s.Rename(ch.ID, "Оставить"); err != nil {
			t.Fatal(err)
		}
	}()
	waitDone(t, s, ch.ID)
	if _, err := s.AppendSpoken(ch.ID, []Spoken{{Role: "user", Text: "Следующий вопрос"}}); err != nil {
		t.Fatal(err)
	}
	if c, running, err := s.Chat(ch.ID); err != nil || running || c.Title != "Оставить" || len(c.Messages) != 3 {
		t.Fatalf("after answer and voice: %+v %v", c, err)
	}
}

// Two devices edit in the same millisecond. One processes its own PATCH response
// only after seeing the other device's edit. Each event must allow a fresh GET.
func TestChatGPTConcurrentPagesReconcileAfterLateReply(t *testing.T) {
	dir := t.TempDir()
	s := New(Config{Dir: dir, Now: func() time.Time { return time.UnixMilli(1234) }})
	create := func(title string) string {
		t.Helper()
		ch, err := s.CreateChat("example", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Rename(ch.ID, title); err != nil {
			t.Fatal(err)
		}
		return ch.ID
	}
	id, other := create("Первый"), create("Второй")
	const base = "/api/platform/chatgpt"
	guard := PageGuard("owner@example.com", func(*http.Request) bool { return true },
		func(*http.Request) map[string]any { return map[string]any{"sub": "owner@example.com"} })
	srv := httptest.NewServer(s.Handler(base, guard))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	pages := []*http.Client{{Transport: &http.Transport{}}, {Transport: &http.Transport{}}}
	request := func(client *http.Client, method, path, body string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, srv.URL+base+"/chats"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = res.Body.Close() })
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s %s: %d", method, path, res.StatusCode)
		}
		return res
	}
	decode := func(res *http.Response, into any) {
		t.Helper()
		defer res.Body.Close()
		if err := json.NewDecoder(res.Body).Decode(into); err != nil {
			t.Fatal(err)
		}
	}
	list := func(client *http.Client) []ChatSummary {
		t.Helper()
		var res struct{ Chats []ChatSummary }
		decode(request(client, "GET", "", ""), &res)
		if len(res.Chats) != 2 {
			t.Fatalf("list length %d", len(res.Chats))
		}
		return res.Chats
	}
	var readers []*bufio.Scanner
	for _, page := range pages {
		t.Cleanup(page.CloseIdleConnections)
		readers = append(readers, bufio.NewScanner(request(page, "GET", "/events", "").Body))
	}
	changed := func() {
		t.Helper()
		for _, reader := range readers {
			for _, line := range []string{"event: changed", "data: {}", ""} {
				if !reader.Scan() || reader.Text() != line {
					t.Fatalf("wanted %q, got %q (%v)", line, reader.Text(), reader.Err())
				}
			}
		}
	}
	changed()
	for _, page := range pages {
		rows := list(page)
		if rows[0].UpdatedAt != rows[1].UpdatedAt || rows[0].ID != min(id, other) {
			t.Fatalf("unstable order on tied timestamps: %+v", rows)
		}
	}
	late := request(pages[0], "PATCH", "/"+id, `{"title":"  Первая    версия "}`)
	changed()
	if row := list(pages[1])[0]; row.ID != id || row.Title != "Первая версия" {
		t.Fatalf("second client missed the first edit: %+v", row)
	}
	var newer, older renameResult
	decode(request(pages[1], "PATCH", "/"+id, `{"title":"  Вторая версия "}`), &newer)
	changed()
	decode(late, &older)
	if !older.OK || !newer.OK || older.ID != id || newer.ID != id || older.Title != "Первая версия" ||
		newer.Title != "Вторая версия" || newer.UpdatedAt <= older.UpdatedAt {
		t.Fatalf("out-of-order replies: %+v %+v", newer, older)
	}
	for _, page := range pages {
		row := list(page)[0]
		var details struct{ Chat Chat }
		decode(request(page, "GET", "/"+id, ""), &details)
		if row.ID != id || row.Title != newer.Title || row.UpdatedAt != newer.UpdatedAt ||
			details.Chat.Title != newer.Title || details.Chat.UpdatedAt != newer.UpdatedAt {
			t.Fatalf("inconsistent read: %+v %+v", row, details.Chat)
		}
	}
	after := New(Config{Dir: dir})
	if saved, _, err := after.Chat(id); err != nil || saved.Title != newer.Title || saved.UpdatedAt != newer.UpdatedAt {
		t.Fatalf("after restart: %+v, %v", saved, err)
	}
}
