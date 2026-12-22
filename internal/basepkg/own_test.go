package basepkg

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func tgz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if tw.Close() != nil || gz.Close() != nil {
		t.Fatal("archive")
	}
	return buf.Bytes()
}

// ownWith serves body as the item's file; the folder has a quote and a space, as a home may.
func ownWith(t *testing.T, id string, tool OwnTool, body []byte, sha string) Own {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }))
	t.Cleanup(srv.Close)
	tool.Files = map[string]OwnFile{"test/cpu": {srv.URL + "/file", sha}}
	return Own{Dir: filepath.Join(t.TempDir(), "it's own"), System: "test/cpu", Tools: map[string]OwnTool{id: tool},
		Client: func(string) *http.Client { return srv.Client() }, Free: func() (uint64, error) { return 50 << 30, nil }}
}

func runs(t *testing.T, o Own, name string, args ...string) string {
	t.Helper()
	out, err := exec.Command(filepath.Join(o.Dir, "bin", name), args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v %s", name, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestOwnInstallsAndRenews(t *testing.T) {
	prog := []byte("#!/bin/sh\necho one \"$@\"\n")
	o := ownWith(t, "jq", OwnTool{Version: "1", Bin: "jq", Plain: true}, prog, sum(prog))
	if st := o.Install(context.Background(), "jq", ""); st.Status != OK {
		t.Fatalf("%+v", st)
	}
	if got := runs(t, o, "jq", "a b"); got != "one a b" {
		t.Fatalf("%q", got)
	}
	if o.Old("jq") {
		t.Fatal("the version of the list is not old")
	}
	next := []byte("#!/bin/sh\necho two\n")
	n := ownWith(t, "jq", OwnTool{Version: "2", Bin: "jq", Plain: true}, next, sum(next))
	n.Dir = o.Dir
	if !n.Old("jq") {
		t.Fatal("an older version must be renewed")
	}
	if st := n.Install(context.Background(), "jq", ""); st.Status != OK || runs(t, n, "jq") != "two" {
		t.Fatalf("%+v", st)
	}
	if _, err := os.Stat(o.home("jq")); err == nil {
		t.Fatal("the old version stays on the disk")
	}
}

func TestOwnRefusesAWrongSumAndKeepsWhatWas(t *testing.T) {
	good := []byte("#!/bin/sh\necho good\n")
	o := ownWith(t, "jq", OwnTool{Version: "1", Bin: "jq", Plain: true}, good, sum(good))
	if st := o.Install(context.Background(), "jq", ""); st.Status != OK {
		t.Fatalf("%+v", st)
	}
	for name, body := range map[string][]byte{"wrong sum": []byte("#!/bin/sh\necho evil\n"), "does not start": []byte("#!/bin/sh\nexit 3\n")} {
		sha := sum(good)
		if name == "does not start" {
			sha = sum(body)
		}
		bad := ownWith(t, "jq", OwnTool{Version: "2", Bin: "jq", Plain: true}, body, sha)
		bad.Dir = o.Dir
		if st := bad.Install(context.Background(), "jq", ""); st.Status != Failed || st.Message == "" {
			t.Fatalf("%s: %+v", name, st)
		}
		if runs(t, o, "jq") != "good" {
			t.Fatalf("%s: the working tool was replaced", name)
		}
		if left, _ := filepath.Glob(filepath.Join(o.Dir, ".new-*")); len(left) != 0 {
			t.Fatalf("%s: left %v", name, left)
		}
	}
}

func TestOwnSaysWhatTheNetworkClosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer srv.Close()
	var proxies []string
	o := Own{Dir: t.TempDir(), System: "test/cpu", Free: func() (uint64, error) { return 50 << 30, nil },
		Tools:  map[string]OwnTool{"jq": {Version: "1", Bin: "jq", Plain: true, Files: map[string]OwnFile{"test/cpu": {srv.URL, "x"}}}},
		Client: func(p string) *http.Client { proxies = append(proxies, p); return srv.Client() }}
	st := o.Install(context.Background(), "jq", "http://p:3128")
	if st.Status != NoAccess || st.Host != "127.0.0.1" || len(proxies) != 2 || proxies[0] != "" || proxies[1] != "http://p:3128" {
		t.Fatalf("%+v %v", st, proxies)
	}
	o.Free = func() (uint64, error) { return 1 << 30, nil }
	if st := o.Install(context.Background(), "jq", ""); st.Status != WaitingDisk {
		t.Fatalf("%+v", st)
	}
}

func TestOwnNpmRunsOnItsOwnNode(t *testing.T) {
	body := tgz(t, map[string]string{
		"node-v1/bin/node":                            "#!/bin/sh\necho node \"$@\"\n",
		"node-v1/include/node/node.h":                 "x",
		"node-v1/lib/node_modules/npm/bin/npm-cli.js": "x",
		"node-v1/lib/node_modules/npm/bin/npx-cli.js": "x",
	})
	o := ownWith(t, "node", OwnTool{Version: "1", Bin: "bin/node", Node: true}, body, sum(body))
	if st := o.Install(context.Background(), "node", ""); st.Status != OK {
		t.Fatalf("%+v", st)
	}
	if got, want := runs(t, o, "npm", "-v"), "node "+o.home("node")+"/lib/node_modules/npm/bin/npm-cli.js -v"; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(o.home("node"), "include")); err == nil {
		t.Fatal("the headers are not needed")
	}
}

func TestOwnArchiveStaysInItsFolder(t *testing.T) {
	body := tgz(t, map[string]string{"top/../../../out": "x"})
	o := ownWith(t, "ripgrep", OwnTool{Version: "1", Bin: "rg"}, body, sum(body))
	if st := o.Install(context.Background(), "ripgrep", ""); st.Status != Failed {
		t.Fatalf("%+v", st)
	}
}

func TestOwnListIsPinned(t *testing.T) {
	hex64 := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for id, tool := range OwnTools {
		if it, ok := ByID(id); !ok || it.Personal {
			t.Errorf("%s is not a system item of the base package", id)
		}
		if len(tool.Files) != 4 {
			t.Errorf("%s: %d systems", id, len(tool.Files))
		}
		for sys, f := range tool.Files {
			if !strings.HasPrefix(f.URL, "https://") || !strings.Contains(f.URL, tool.Version) || !hex64.MatchString(f.SHA256) {
				t.Errorf("%s %s: %+v", id, sys, f)
			}
		}
	}
}

func TestLookPastTheLauncher(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(a, "npm"), []byte("#!/bin/sh\n# the marker\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	look := LookPast(a+string(os.PathListSeparator)+b, "the marker")
	if p, err := look("npm"); err == nil {
		t.Fatalf("a launcher was taken for the tool: %s", p)
	}
	if err := os.WriteFile(filepath.Join(b, "npm"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if p, err := look("npm"); err != nil || p != filepath.Join(b, "npm") {
		t.Fatal(p, err)
	}
}

// The person is asked only for what the runtime cannot bring, and for what it tried and could not.
func TestViewAsksOnlyForWhatIsNotBroughtHere(t *testing.T) {
	look := Look{LookPath: lookWith(allBut("node", "ripgrep", "ffmpeg")), Manager: Apt, Voice: Voice{Ready: true},
		Own: map[string]ItemState{"node": {ID: "node", Status: Installing}, "ripgrep": {ID: "ripgrep", Status: Missing}}}
	v := MakeView(look)
	if line(v, "node").Status != Installing || line(v, "node").Command != "" || line(v, "ripgrep").Command != "" || v.Done {
		t.Fatalf("%+v", v.Items)
	}
	if !strings.HasSuffix(v.Command, " ffmpeg") || strings.Contains(v.Command, "npm") {
		t.Fatalf("%q", v.Command)
	}
	look.Own["node"] = ItemState{ID: "node", Status: NoAccess, Host: "nodejs.org", Message: "нет доступа"}
	v = MakeView(look)
	if l := line(v, "node"); l.Status != NoAccess || l.Host != "nodejs.org" || l.Command == "" || !strings.Contains(v.Command, "npm") {
		t.Fatalf("%+v %q", l, v.Command)
	}
}
