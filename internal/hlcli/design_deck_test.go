package hlcli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/design"
)

func TestADeckIsMadeAndDressedFromTheCommandLine(t *testing.T) {
	t.Setenv("RUNTIME_LOCALE", "")
	root := t.TempDir()
	l := design.New(design.Config{LibraryDir: root, DataDir: t.TempDir(), Offline: true, Texts: design.Texts{Tag: "test-design", CLI: "harnessly", AppName: "acme"}})
	t.Cleanup(l.StopWatching)
	api := &design.API{L: l, CLIToken: func(r *http.Request) bool { return r.Header.Get("x-cli-token") == "tok" }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code, v, _ := api.CLIPages(r).Split()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}))
	t.Cleanup(srv.Close)
	env := map[string]string{"HARNESSLY_URL": srv.URL, "HARNESSLY_CLI_TOKEN": "tok"}
	run := func(args ...string) result { return runWith(t, t.TempDir(), env, "", args...) }

	r := run("design", "new", "Pitch", "--slides", "--count", "6")
	if r.code != 0 || !strings.Contains(r.out, "design layouts deck") || !strings.Contains(r.out, "--layout deck/<id>") || strings.Contains(r.out, "UI kit") {
		t.Fatalf("new: %d %s %s", r.code, r.out, r.errs)
	}
	s, err := l.ReadDeckSettings("pitch")
	if err != nil || !l.IsSlides("pitch") || s.Slides == nil || *s.Slides != 6 {
		t.Fatalf("not a deck of six slides: %+v %v", s, err)
	}
	if r := run("design", "page", "create", "pitch", "--title", "Two", "--layout", "deck/number"); r.code != 0 {
		t.Fatalf("page: %d %s", r.code, r.errs)
	}
	if b, err := os.ReadFile(filepath.Join(root, "pitch", "project", "Two.dc.html")); err != nil || !strings.Contains(string(b), `class="slide on-acc"`) {
		t.Fatalf("the slide is not made from its layout: %v %s", err, b)
	}
	r = run("design", "deck", "pitch", "--colors", "bg=#f4efe6,ink=#1d1a16,acc=#d4502a", "--font", "golos")
	if r.code != 0 || !strings.Contains(r.out, "Theme own, font golos") || !strings.Contains(r.out, "--deck-acc\t#d4502a") {
		t.Fatalf("deck: %d %s %s", r.code, r.out, r.errs)
	}
	if r := run("design", "deck", "pitch", "--colors", "bg=#ffffff,ink=#aaaaaa,acc=#d4502a"); r.code != 1 || !strings.Contains(r.errs, "7:1") {
		t.Fatalf("unreadable colours: %d %s", r.code, r.errs)
	}
	for _, bad := range [][]string{{"design", "deck"}, {"design", "deck", "pitch", "--colors", "blue"}, {"design", "new", "X", "--count", "5"}} {
		if r := run(bad...); r.code != 2 {
			t.Errorf("%v: %d %s", bad, r.code, r.errs)
		}
	}
	if r := run("design", "layouts", "deck"); r.code != 0 || strings.Count(r.out, "\ndeck/") != len(design.DeckLayouts()) || strings.Count(r.out, "The slide ") != 8 || !strings.Contains(r.out, "deck/cover\t") {
		t.Errorf("layouts: %d %s", r.code, r.out)
	}
}

func TestDesignCheckFailsWhileASlideHasAnError(t *testing.T) {
	level := "error"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"artifact":"pitch","finished":true,"failure":null,"boards":[{"title":"One","path":"One.dc.html","status":"warning","shots":[],` +
			`"findings":[{"rule":"small-text","level":"` + level + `","message":"15 px"}]}],"sources":[],"deck":[{"rule":"pills","level":"warning","message":"x"}]}`))
	}))
	t.Cleanup(srv.Close)
	env := map[string]string{"HARNESSLY_URL": srv.URL, "HARNESSLY_CLI_TOKEN": "tok"}
	r := runWith(t, t.TempDir(), env, "", "design", "check", "pitch")
	if r.code != 1 || !strings.Contains(r.errs, "1 error") || !strings.Contains(r.out, "small-text") {
		t.Fatalf("an error passes: %d %s %s", r.code, r.out, r.errs)
	}
	// Another slide was edited: this one's error is not that edit's.
	if r := runWith(t, t.TempDir(), env, "", "design", "check", "pitch", "--board", "Two.dc.html"); r.code != 0 {
		t.Fatalf("an edit answers for the whole deck: %d %s", r.code, r.errs)
	}
	if r := runWith(t, t.TempDir(), env, "", "design", "check", "pitch", "--board", "One.dc.html"); r.code != 1 {
		t.Fatalf("the edited slide's own error passes: %d %s", r.code, r.errs)
	}
	level = "warning"
	if r := runWith(t, t.TempDir(), env, "", "design", "check", "pitch"); r.code != 0 {
		t.Fatalf("a warning fails the check: %d %s", r.code, r.errs)
	}
}
