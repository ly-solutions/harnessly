package envsetup

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

type fakeApps struct {
	installed map[string]string // item → folder
	locked    map[string]bool
	pruned    [][]string
	// values are the installation's values each item was installed with; wants are the names the package asks for.
	values map[string]map[string]string
	wants  []string
}

func (a *fakeApps) Install(dir, itemID string, locked bool, install map[string]string, _ []string) (string, string, bool, []string, error) {
	if _, err := os.Stat(filepath.Join(dir, "harnessly", "app.json")); err != nil {
		return "", "", false, nil, err
	}
	changed := a.installed[itemID] != dir || a.locked[itemID] != locked
	a.installed[itemID], a.locked[itemID] = dir, locked
	if a.values != nil {
		a.values[itemID] = install
	}
	var missing []string
	for _, n := range a.wants {
		if install[n] == "" {
			missing = append(missing, n)
		}
	}
	return "acme.kit", "1.2.0", changed, missing, nil
}
func (a *fakeApps) Has(itemID string) bool { _, ok := a.installed[itemID]; return ok }
func (a *fakeApps) Prune(keep []string) ([]string, error) {
	a.pruned = append(a.pruned, keep)
	return nil, nil
}

func TestAnAppIsInstalledFromTheFolderOfARepositoryAndPrunedAfterAFullRun(t *testing.T) {
	f := newFixture(t)
	apps := &fakeApps{installed: map[string]string{}, locked: map[string]bool{}}
	f.r.Apps = apps
	f.handle = func(c Cmd) reply {
		if c.Name == "git" && c.Args[0] == "clone" {
			dir := c.Args[len(c.Args)-1]
			_ = os.MkdirAll(filepath.Join(dir, "apps", "kit", "harnessly"), 0o755)
			_ = os.WriteFile(filepath.Join(dir, "apps", "kit", "harnessly", "app.json"), []byte("{}"), 0o644)
		}
		return reply{}
	}
	app := hubproto.EnvItem{ItemID: "a1", Kind: hubproto.EnvKindApp, Name: "Кит", Layer: "org", Pinned: true,
		Source: json.RawMessage(`{"from":"repo","repoUrl":"https://gitlab.com/acme/kit.git","branch":"main","path":"apps/kit"}`)}
	noPath := hubproto.EnvItem{ItemID: "a2", Kind: hubproto.EnvKindApp, Name: "Без папки", Layer: "org",
		Source: json.RawMessage(`{"from":"repo","repoUrl":"https://gitlab.com/acme/kit.git"}`)}
	f.setList(app, noPath)
	f.r.Tick(context.Background())
	run := f.onlyRun()
	if s := f.step(run, "a1"); s.Status != hubproto.EnvOK || s.Message != "поставлено: acme.kit" || s.Version != "1.2.0" {
		t.Fatalf("a1: %+v", s)
	}
	if !apps.locked["a1"] || filepath.Base(apps.installed["a1"]) != "kit" {
		t.Fatalf("installed: %+v %+v", apps.installed, apps.locked)
	}
	if s := f.step(run, "a2"); s.Status != hubproto.EnvError {
		t.Fatalf("a2: %+v", s)
	}
	if len(apps.pruned) != 1 || len(apps.pruned[0]) != 2 {
		t.Fatalf("pruned: %v", apps.pruned)
	}

	// A look changes nothing and does not prune.
	f.request("look-run-01", hubproto.RunCheck)
	f.r.Tick(context.Background())
	if s := f.step(f.runFile("look-run-01"), "a1"); s.Status != hubproto.EnvSkipped {
		t.Fatalf("look: %+v", s)
	}
	if len(apps.pruned) != 1 {
		t.Fatalf("a look pruned: %v", apps.pruned)
	}
}

func TestAMachineWithoutAppsSaysSo(t *testing.T) {
	f := newFixture(t)
	f.setList(hubproto.EnvItem{ItemID: "a1", Kind: hubproto.EnvKindApp, Name: "Кит", Layer: "org",
		Source: json.RawMessage(`{"from":"repo","repoUrl":"https://gitlab.com/acme/kit.git","path":"apps/kit"}`)})
	f.r.Tick(context.Background())
	if s := f.step(f.onlyRun(), "a1"); s.Status != hubproto.EnvError || s.Message != "эта машина не ставит приложения" {
		t.Fatalf("%+v", s)
	}
}

// The hub's values for the package reach the install; an app the installation has no service for is skipped as not
// configured, not failed.
func TestAnAppGetsTheInstallationsValues(t *testing.T) {
	f := newFixture(t)
	apps := &fakeApps{installed: map[string]string{}, locked: map[string]bool{}, values: map[string]map[string]string{}, wants: []string{"boardsUrl"}}
	f.r.Apps = apps
	f.handle = func(c Cmd) reply {
		if c.Name == "git" && c.Args[0] == "clone" {
			dir := c.Args[len(c.Args)-1]
			_ = os.MkdirAll(filepath.Join(dir, "apps", "boards", "harnessly"), 0o755)
			_ = os.WriteFile(filepath.Join(dir, "apps", "boards", "harnessly", "app.json"), []byte("{}"), 0o644)
		}
		return reply{}
	}
	f.setList(
		hubproto.EnvItem{ItemID: "b1", Kind: hubproto.EnvKindApp, Name: "Доски", Layer: "org",
			Source: json.RawMessage(`{"from":"repo","repoUrl":"https://gitlab.com/acme/boards.git","path":"apps/boards","install":{"boardsUrl":"https://boards.example"}}`)},
		hubproto.EnvItem{ItemID: "b2", Kind: hubproto.EnvKindApp, Name: "Доски без адреса", Layer: "org",
			Source: json.RawMessage(`{"from":"repo","repoUrl":"https://gitlab.com/acme/boards.git","path":"apps/boards"}`)},
	)
	f.r.Tick(context.Background())
	run := f.onlyRun()
	if s := f.step(run, "b1"); s.Status != hubproto.EnvOK || apps.values["b1"]["boardsUrl"] != "https://boards.example" {
		t.Fatalf("b1: %+v, values %v", s, apps.values["b1"])
	}
	if s := f.step(run, "b2"); s.Status != hubproto.EnvSkipped || s.Message != "не настроено: у хаба нет адреса сервиса (boardsUrl)" {
		t.Fatalf("b2: %+v", s)
	}
}

// An app off for the whole organization is not downloaded; turned on it comes, turned off again it stays and is not
// updated.
func TestAnAppOffForEverybodyIsNotDownloaded(t *testing.T) {
	head, lsExit, ls := "aaa", 0, 0
	f, clock := headsFixture(t, &head, &lsExit, &ls)
	apps := &fakeApps{installed: map[string]string{}, locked: map[string]bool{}}
	f.r.Apps = apps
	clones := 0
	git := f.handle
	f.handle = func(c Cmd) reply {
		if c.Name == "git" && c.Args[0] == "clone" {
			clones++
			dir := c.Args[len(c.Args)-1]
			_ = os.MkdirAll(filepath.Join(dir, "harnessly-app", "harnessly"), 0o755)
			_ = os.WriteFile(filepath.Join(dir, "harnessly-app", "harnessly", "app.json"), []byte("{}"), 0o644)
		}
		return git(c)
	}
	list := func(off string) {
		f.setList(hubproto.EnvItem{ItemID: "builtin-app-boards", Kind: hubproto.EnvKindApp, Name: "Доски", Layer: "org",
			Source: json.RawMessage(`{"from":"repo","repoUrl":"https://git.example.org/boards","branch":"main","path":"harnessly-app"` + off + `}`)})
	}
	tick := func() hubproto.EnvApplied {
		t.Helper()
		f.r.Tick(context.Background())
		st := f.r.readState()
		if len(st.Items) != 1 || st.Items[0].Status != hubproto.EnvOK {
			t.Fatalf("state: %+v", st.Items)
		}
		return st.Items[0]
	}

	list(`,"off":true`)
	if it := tick(); clones != 0 || len(apps.installed) != 0 || it.Message != "выключено у всех: на машину не загружается" {
		t.Fatalf("off: %d clones, installed %v, %+v", clones, apps.installed, it)
	}
	*clock = clock.Add(31 * time.Minute)
	if tick(); clones != 0 || ls != 0 {
		t.Fatalf("off, later: %d clones, %d looks at the branch", clones, ls)
	}

	list("")
	if tick(); clones != 1 || !apps.Has("builtin-app-boards") {
		t.Fatalf("on: %d clones, installed %v", clones, apps.installed)
	}

	list(`,"off":true`)
	if it := tick(); it.Message != "выключено у всех: остаётся на машине, но не показывается" {
		t.Fatalf("off again: %+v", it)
	}
	head = "bbb"
	*clock = clock.Add(31 * time.Minute)
	tick()
	if last := apps.pruned[len(apps.pruned)-1]; clones != 1 || ls != 0 || !apps.Has("builtin-app-boards") || len(last) != 1 {
		t.Fatalf("off again: %d clones, %d looks, installed %v, kept %v", clones, ls, apps.installed, last)
	}
}
