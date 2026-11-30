package apps

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPaneObjectLinks(t *testing.T) {
	const matcher = `"objectLinks": ["https://boards.example.org/b/{object}"], `
	from := `"entry": "ui/index.html", "targets": ["pane"]`
	raw := strings.Replace(cashback, from, matcher+from, 1)
	if _, problems := ParseManifest([]byte(raw)); len(problems) != 0 {
		t.Fatalf("valid declaration: %v", problems)
	}
	for _, change := range []string{
		"http://boards.example.org/b/{object}", "https://*.example.org/b/{object}",
		"https://boards.example.org/b/{object}/edit", "https://boards.example.org/b/{object}?format=pdf",
		"https://user@boards.example.org/b/{object}",
	} {
		_, problems := ParseManifest([]byte(strings.Replace(raw, "https://boards.example.org/b/{object}", change, 1)))
		if problemAt(problems, "views[0].objectLinks[0]") == nil {
			t.Errorf("%q: wanted an invalid address error, got %v", change, problems)
		}
	}
	_, problems := ParseManifest([]byte(strings.Replace(raw, from, `"entry": "ui/index.html", "targets": ["chat"]`, 1)))
	if problemAt(problems, "views[0].objectLinks") == nil {
		t.Fatalf("wanted a non-pane error: %v", problems)
	}
}

func TestRegisteredPaneObjectLink(t *testing.T) {
	r := Open(t.TempDir())
	dir := scaffold(t, "acme.demo", "pane-chat")
	path := filepath.Join(dir, ManifestPath)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	manifest, ps := ParseManifest(raw)
	if len(ps) != 0 {
		t.Fatal(ps)
	}
	for i, view := range manifest.Views {
		if contains(view.Targets, TargetPane) {
			manifest.Views[i].ObjectLinks = []string{"https://boards.example.org/b/{object}"}
		}
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"https://boards.example.org/b/one%2Dtwo/?local=value#headline", "https://boards.example.org:443/b/one-two"} {
		if r.HasPaneObjectLink(raw) {
			t.Fatalf("matched before install: %s", raw)
		}
	}
	if _, ps, err := r.Install(dir, InstallOptions{}); err != nil || len(ps) != 0 {
		t.Fatalf("install: %v %v", ps, err)
	}
	if !r.HasPaneObjectLink("https://BOARDS.example.org:443/b/one%2Dtwo/?local=value#headline") {
		t.Fatal("expected the installed view to recognize the link")
	}
	for _, raw := range []string{
		"https://other.example.org/b/slug", "https://boards.example.org:444/b/slug", "https://boards.example.org/b/slug/edit",
		"https://boards.example.org/b/slug%2Fedit", "https://user@boards.example.org/b/slug", "http://boards.example.org/b/slug",
	} {
		if r.HasPaneObjectLink(raw) {
			t.Errorf("unexpected match: %s", raw)
		}
	}
	if err := r.SetOff("acme.demo", true); err != nil {
		t.Fatal(err)
	}
	if r.HasPaneObjectLink("https://boards.example.org/b/slug") {
		t.Fatal("a disabled app must not claim a publish result")
	}
}
