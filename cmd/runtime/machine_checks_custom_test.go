package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/agents/cliupdate"
	"github.com/ly-solutions/harnessly/internal/envsetup"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/preflight"
)

const checksDocument = `schemaVersion: 1
checks:
  - id: vpn
    title: {en: Company VPN, ru: VPN компании}
    description: {en: The internal Git does not answer without it, ru: Без него не отвечает внутренний Git}
    check: |
      echo x >> "$HOME/looked"
      test -e "$HOME/up" || { echo "no tunnel"; exit 1; }
    fix:
      button: {en: Connect, ru: Подключить}
      script: |
        echo x >> "$HOME/fixed"
        touch "$HOME/up"
  - {id: broken, title: Broken, check: exit 1, fix: {button: Try, script: "echo the store is closed; exit 4"}}
  - {id: plain, title: Plain, order: 1, check: "echo fine"}
  - {id: not-here, title: Not here, check: exit 3}
  - {id: ffmpeg, order: 2, title: {ru: Нет звука}, description: From the company store, button: Get it}
  - {id: tmux, hidden: true}
`

func (m *installed) checks() (map[string]machineCheck, []string) {
	m.t.Helper()
	var got struct {
		Checks []machineCheck `json:"checks"`
	}
	if err := json.Unmarshal([]byte(m.get(m.routes(), platformAPI+"/machine/checks")), &got); err != nil {
		m.t.Fatal(err)
	}
	by, ids := map[string]machineCheck{}, []string{}
	for _, c := range got.Checks {
		by[c.ID] = c
		ids = append(ids, c.ID)
	}
	return by, ids
}

func (m *installed) routes() []gate.Route { return machineCheckRoutes(m.d, nil) }

// fix presses a button; the answer is the code and the error's text.
func (m *installed) fix(body string) (int, string) {
	m.t.Helper()
	q, r := httptest.NewRequest(http.MethodPost, platformAPI+"/machine/checks/fix", strings.NewReader(body)), httptest.NewRecorder()
	for _, rt := range m.routes() {
		if rt.Match(q) {
			rt.Handler.ServeHTTP(r, q)
		}
	}
	var out struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(r.Body.Bytes(), &out)
	return r.Code, out.Error
}

func (m *installed) count(name string) int {
	raw, _ := os.ReadFile(filepath.Join(m.d.Home, name))
	return strings.Count(string(raw), "\n")
}

func newInstalledChecks(t *testing.T) *installed {
	t.Helper()
	t.Setenv("RUNTIME_VOICE_ENGINE", "off")
	m := newInstalled(t)
	m.d.Tools = preflight.New(m.d.Home)
	return m
}

func TestTheInstallationsChecksOnThePage(t *testing.T) {
	m := newInstalledChecks(t)
	m.holds(checksDocument, "")
	m.h.apply()
	got, ids := m.checks()
	vpn := got["custom:vpn"]
	if vpn.OK || !vpn.Fixable || vpn.Title != "Company VPN" || vpn.Detail != "no tunnel" || vpn.Button != "Connect" || vpn.Source != sourceInstallation ||
		vpn.Texts == nil || vpn.Texts.Title.Ru != "VPN компании" || vpn.Texts.Button.Ru != "Подключить" || vpn.Description == "" || vpn.FixCommand != "" {
		t.Errorf("vpn: %+v", vpn)
	}
	if c := got["custom:plain"]; !c.OK || c.Fixable || c.Detail != "fine" {
		t.Errorf("plain: %+v", c)
	}
	if c := got["ffmpeg"]; c.Title != "ffmpeg" || c.Description != "From the company store" || c.Button != "Get it" || c.Texts.Title.Ru != "Нет звука" || c.Source != "" {
		t.Errorf("a built-in check with other words: %+v", c)
	}
	if _, there := got["tmux"]; there || slices.Contains(ids, "custom:not-here") {
		t.Errorf("a hidden check, or one that is not for this machine, is listed: %v", ids)
	}
	if want := []string{"custom:plain", "ffmpeg", "custom:vpn", "custom:broken"}; !slices.Equal(ids[:4], want) {
		t.Errorf("the order: %v", ids)
	}

	// Looking never runs a fix, and only a press of the check's own button does.
	for range 3 {
		m.checks()
	}
	for body, want := range map[string]int{
		`{"id":"custom:vpn"}`:                                                400,
		`{"id":"custom:vpn","explicit":false}`:                               400,
		`{"id":"custom:plain","explicit":true}`:                              400,
		`{"id":"custom:gone","explicit":true,"script":"touch $HOME/fixed"}`:  404,
		`{"id":"custom:ffmpeg","explicit":true,"check":"touch $HOME/fixed"}`: 404,
	} {
		if code, said := m.fix(body); code != want || said == "" {
			t.Errorf("%s: %d %q", body, code, said)
		}
	}
	if m.count("fixed") != 0 {
		t.Fatal("a fix ran that nobody asked for")
	}
	looked := m.count("looked")
	if code, said := m.fix(`{"id":"custom:vpn","explicit":true,"script":"echo other >> $HOME/other"}`); code != 200 {
		t.Fatalf("%d %s", code, said)
	}
	if m.count("fixed") != 1 || m.count("looked") != looked+1 || m.count("other") != 0 {
		t.Errorf("%d fixes, %d more looks", m.count("fixed"), m.count("looked")-looked)
	}
	if got, _ := m.checks(); !got["custom:vpn"].OK || got["custom:vpn"].Fixable {
		t.Errorf("after the fix: %+v", got["custom:vpn"])
	}
	if code, said := m.fix(`{"id":"custom:broken","explicit":true}`); code != 500 || said != "the store is closed" {
		t.Errorf("a fix that failed: %d %q", code, said)
	}

	// What the document no longer has cannot be run, also in the seconds before the watcher sees it.
	m.holds("schemaVersion: 1\n", "")
	if code, _ := m.fix(`{"id":"custom:vpn","explicit":true}`); code != 404 || m.count("fixed") != 1 {
		t.Errorf("a removed check: %d", code)
	}
}

func TestNoChecksWithoutThePolicy(t *testing.T) {
	m := newInstalledChecks(t)
	m.allow.Setup = false
	m.holds(checksDocument, "")
	m.h.apply()
	got, ids := m.checks()
	if slices.ContainsFunc(ids, func(id string) bool { return strings.HasPrefix(id, "custom:") }) || got["ffmpeg"].Texts != nil {
		t.Errorf("%v", ids)
	}
	if code, said := m.fix(`{"id":"custom:vpn","explicit":true}`); code != 403 || !strings.Contains(said, "policy") {
		t.Errorf("%d %q", code, said)
	}
	if m.count("looked")+m.count("fixed") != 0 {
		t.Error("a script ran")
	}
}

// A machine without the document's checks answers what it always did.
func TestWithoutChecksTheAnswerIsAsItWas(t *testing.T) {
	m := newInstalledChecks(t)
	keys := func() string {
		t.Helper()
		var got struct {
			Checks []map[string]any `json:"checks"`
		}
		if err := json.Unmarshal([]byte(m.get(m.routes(), platformAPI+"/machine/checks")), &got); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, c := range got.Checks {
			if len(c) != 6 {
				t.Errorf("%v has another shape", c)
			}
			for _, k := range []string{"id", "ok", "title", "detail", "fix_command", "fixable"} {
				if _, there := c[k]; !there {
					t.Errorf("%v has no %s", c["id"], k)
				}
			}
			out = append(out, c["id"].(string))
		}
		return strings.Join(out, " ")
	}
	before := keys()
	m.holds("schemaVersion: 1\nmachines: {memory: on}\n", "")
	m.h.apply()
	if after := keys(); after != before {
		t.Errorf("before: %s\nafter:  %s", before, after)
	}
	if body := m.get(m.routes(), platformAPI+"/machine/config"); strings.Contains(body, "checks") || strings.Contains(body, "etup\"") {
		t.Errorf("machine/config: %s", body)
	}
}

func TestThePolicyThatDoesNotKnowSetup(t *testing.T) {
	m := newInstalledChecks(t)
	policy := filepath.Join(m.d.DataDir, "policy.toml")
	m.a.write(t, "policy.toml", "terminal = true")
	see := func(document string, allow hubproto.EnvAllow, needs ...string) (machineCheck, bool) {
		t.Helper()
		allow.PolicyFile = policy
		m.allow = allow
		m.holds(document, "")
		if document != "" {
			// As the hub sends it to a machine that did not offer the setup: no scripts, and the word that there are some.
			file := filepath.Join(m.d.DataDir, "environment.json")
			var held struct {
				Rev          int64                       `json:"rev"`
				Hash         string                      `json:"hash"`
				Items        []hubproto.EnvItem          `json:"items"`
				Installation *hubproto.InstallationBlock `json:"installation"`
			}
			if err := readJSONFile(file, &held); err != nil {
				t.Fatal(err)
			}
			held.Installation.Checks, held.Installation.NeedsSetup = nil, needs
			raw, _ := json.Marshal(held)
			m.a.write(t, "environment.json", string(raw))
		}
		m.h.apply()
		got, _ := m.checks()
		c, there := got["installation_setup_off"]
		return c, there
	}
	unset := hubproto.EnvAllow{Unmentioned: []string{hubproto.PolicyKeySetup}}
	c, there := see(checksDocument, unset, hubproto.NeedsChecks)
	if !there || c.OK || c.Fixable || c.Detail != policy || c.FixCommand != `printf '\nsetup = true\n' >> '`+policy+`'` {
		t.Errorf("%v %+v", there, c)
	}
	if _, there := see(checksDocument, hubproto.EnvAllow{}, hubproto.NeedsChecks); there {
		t.Error("`setup = false` is an answer")
	}
	if _, there := see(checksDocument, unset); there {
		t.Error("a document that needs no setup")
	}
	if _, there := see("", unset); there {
		t.Error("no document")
	}
}

func TestChecksHereRunNothing(t *testing.T) {
	m := newInstalledChecks(t)
	m.holds(checksDocument, "")
	config := func() map[string]installationCheck {
		t.Helper()
		var st defaultsState
		if err := json.Unmarshal([]byte(m.get(m.routes(), platformAPI+"/machine/config")), &st); err != nil {
			t.Fatal(err)
		}
		out := map[string]installationCheck{}
		for _, c := range st.Checks {
			out[c.ID] = c
		}
		return out
	}
	machineDefaults.Store(nil) // without the watcher nobody has given the runner its checks yet
	got := config()
	if len(got) != 6 || got["vpn"].State != checkUnfinished || !got["vpn"].Fix || got["tmux"].State != checkHidden || got["ffmpeg"].State != checkWords || m.count("looked") != 0 {
		t.Errorf("%d looks, %+v", m.count("looked"), got)
	}
	m.checks()
	got = config()
	if v := got["vpn"]; v.State != envsetup.CheckFailed || v.Detail != "no tunnel" || v.At == 0 || got["not-here"].State != envsetup.CheckAbsent || got["plain"].State != envsetup.CheckOK {
		t.Errorf("%+v", got)
	}
	m.allow.Setup = false
	m.holds(checksDocument, "")
	if got := config(); got["vpn"].State != checkPolicy {
		t.Errorf("%+v", got["vpn"])
	}
}

// The document's words reach a check only by an id hubproto.BuiltinChecks has, so the list is the code's.
func TestBuiltinChecksAreTheOnesTheCodeMakes(t *testing.T) {
	made := map[string]bool{}
	fset := token.NewFileSet()
	for _, name := range []string{"machine_checks.go", "agent_clis.go", "selftest.go", "selftest_screen.go"} {
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if set, ok := n.(*ast.AssignStmt); ok {
				for i, l := range set.Lhs { // wall.ID, wall.Title = "…", "…"
					sel, isField := l.(*ast.SelectorExpr)
					if !isField || sel.Sel.Name != "ID" || len(set.Rhs) != len(set.Lhs) {
						continue
					}
					if text, ok := set.Rhs[i].(*ast.BasicLit); ok {
						id, _ := strconv.Unquote(text.Value)
						made[id] = true
					}
				}
				return true
			}
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			if typ, ok := lit.Type.(*ast.Ident); !ok || typ.Name != "machineCheck" {
				return true
			}
			for _, el := range lit.Elts {
				kv, ok := el.(*ast.KeyValueExpr)
				if !ok || kv.Key.(*ast.Ident).Name != "ID" {
					continue
				}
				value, every := kv.Value, []string{""}
				if sum, ok := value.(*ast.BinaryExpr); ok {
					value, every = sum.X, nil
					for _, cli := range cliupdate.CLIs {
						every = append(every, cli.Name)
					}
				}
				text, ok := value.(*ast.BasicLit)
				if !ok {
					t.Fatalf("%s: an id this test cannot read", fset.Position(kv.Pos()))
				}
				id, _ := strconv.Unquote(text.Value)
				for _, more := range every {
					made[id+more] = true
				}
			}
			return true
		})
	}
	if len(made) < 20 {
		t.Fatalf("only %d ids were found in the code", len(made))
	}
	for id := range made {
		if !slices.Contains(hubproto.BuiltinChecks, id) {
			t.Errorf("hubproto.BuiltinChecks lacks %s", id)
		}
	}
	for _, id := range hubproto.BuiltinChecks {
		if !made[id] {
			t.Errorf("hubproto.BuiltinChecks has %s, which nothing makes", id)
		}
	}
}
