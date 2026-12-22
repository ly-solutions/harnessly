package hlcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func runDoctor(t *testing.T, ffmpeg string, args ...string) (string, int) {
	t.Helper()
	env := map[string]string{"RUNTIME_DESIGN_FFMPEG": ffmpeg}
	var out bytes.Buffer
	code := Run(append([]string{"doctor"}, args...), Env{Getenv: func(k string) string { return env[k] }, Stdout: &out, Stderr: &out, Home: t.TempDir()})
	return out.String(), code
}

func TestDoctorRenderReportsTheFailedStepAndExits1(t *testing.T) {
	t.Setenv("RUNTIME_DESIGN_FFMPEG", filepath.Join(t.TempDir(), "no-ffmpeg"))
	t.Setenv("RUNTIME_DESIGN_CHROME", "")
	out, code := runDoctor(t, filepath.Join(t.TempDir(), "no-ffmpeg"), "render")
	if code != 1 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if !strings.Contains(out, "[FAIL]") && !strings.Contains(out, "RND-10") {
		t.Fatalf("no failed step in\n%s", out)
	}
	if !strings.Contains(out, "NOT ready") || !strings.Contains(out, "->") {
		t.Fatalf("no verdict or hint in\n%s", out)
	}
}

func TestDoctorRenderJSON(t *testing.T) {
	t.Setenv("RUNTIME_DESIGN_FFMPEG", filepath.Join(t.TempDir(), "no-ffmpeg"))
	out, code := runDoctor(t, filepath.Join(t.TempDir(), "no-ffmpeg"), "render", "--json")
	if code != 1 {
		t.Fatalf("exit %d", code)
	}
	var rep struct {
		OK    bool `json:"ok"`
		Steps []struct {
			ID   string `json:"id"`
			Code string `json:"code"`
		} `json:"steps"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &rep); err != nil || rep.OK || len(rep.Steps) != 4 {
		t.Fatalf("%v %+v\n%s", err, rep, out)
	}
}

func TestDoctorUsage(t *testing.T) {
	if _, code := runDoctor(t, "", "nonsense"); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if out, code := runDoctor(t, ""); code != 0 || !strings.Contains(out, "doctor render") {
		t.Fatalf("help: %d %q", code, out)
	}
}

// doctor preview says which slot names do not resolve, with what to do, and exits 1.
func TestDoctorPreviewNXDOMAIN(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/cli/preview/check" || r.Header.Get("x-cli-token") != "tok" {
			w.WriteHeader(404)
			return
		}
		_, _ = w.Write([]byte(`{"mode":"auto","source":"domain","domain":"preview.example.com","origins":[` +
			`{"origin":"https://s1-a.preview.example.com","host":"s1-a.preview.example.com","state":"not-found","error":"the name does not resolve (NXDOMAIN)"},` +
			`{"origin":"https://s2-a.preview.example.com","host":"s2-a.preview.example.com","state":"ok","addresses":["203.0.113.5"]}],` +
			`"hint":"the preview names are not in DNS: add a wildcard record"}`))
	}))
	t.Cleanup(srv.Close)
	env := map[string]string{"HARNESSLY_URL": srv.URL, "HARNESSLY_CLI_TOKEN": "tok"}
	var out bytes.Buffer
	code := Run([]string{"doctor", "preview"}, Env{Getenv: func(k string) string { return env[k] }, Stdout: &out, Stderr: &out, Home: t.TempDir()})
	if code != 1 {
		t.Fatalf("exit %d\n%s", code, out.String())
	}
	for _, want := range []string{"RUNTIME_PREVIEW_DOMAIN=preview.example.com", "[FAIL] https://s1-a.preview.example.com", "NXDOMAIN",
		"[ok  ] https://s2-a.preview.example.com  -> 203.0.113.5", "-> the preview names are not in DNS"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("no %q in\n%s", want, out.String())
		}
	}
}

func runDoctorUpdate(t *testing.T, answer string, args ...string) (string, int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/cli/update" || r.Header.Get("x-cli-token") != "tok" {
			w.WriteHeader(404)
			return
		}
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	env := map[string]string{"HARNESSLY_URL": srv.URL, "HARNESSLY_CLI_TOKEN": "tok"}
	var out bytes.Buffer
	code := Run(append([]string{"doctor", "update"}, args...), Env{Getenv: func(k string) string { return env[k] }, Stdout: &out, Stderr: &out, Home: t.TempDir()})
	return out.String(), code
}

// doctor update shows the channel and what it offers, and the reason when the stable channel has nothing to offer.
func TestDoctorUpdateShowsTheChannel(t *testing.T) {
	for name, tc := range map[string]struct {
		answer string
		want   []string
	}{
		"stable with a newer release": {
			`{"current":"0.16.100","latest":"0.16.180","url":"https://example.org/v0.16.180","updateAvailable":true,"channel":"stable","checking":true,"source":"releases"}`,
			[]string{"version: 0.16.100", "channel stable (RUNTIME_UPDATE_CHANNEL)", "newer on this channel: 0.16.180  https://example.org/v0.16.180"}},
		"latest, nothing newer": {
			`{"current":"0.16.200","latest":"0.16.200","updateAvailable":false,"channel":"latest","checking":true,"source":"releases"}`,
			[]string{"channel latest", "this channel is at 0.16.200: nothing newer"}},
		"stable without a pointer": {
			`{"current":"0.16.100","updateAvailable":false,"channel":"stable","note":"No stable release is named at https://example.org/stable.json yet","checking":true,"source":"releases"}`,
			[]string{"channel stable", "[warn] No stable release is named at https://example.org/stable.json yet"}},
		"a machine of a hub": {
			`{"current":"0.16.100","updateAvailable":false,"checking":false,"source":"hub","machine":{"mode":"auto","checked":true,"upToDate":true,"version":"0.16.100"}}`,
			[]string{"the programs this machine's hub serves", "machine programs: auto mode, up to date (0.16.100)"}},
		"a fleet machine": {
			`{"current":"0.16.100","updateAvailable":false,"checking":false,"source":"fleet","machine":{"mode":"fleet","checked":true,"upToDate":true}}`,
			[]string{"a rollout brings whole releases", "machine programs: fleet mode, up to date"}},
		"a build from source": {
			`{"current":"dev","updateAvailable":false,"checking":false,"source":"none"}`,
			[]string{"this runtime looks for none"}},
	} {
		out, code := runDoctorUpdate(t, tc.answer)
		if code != 0 {
			t.Fatalf("%s: exit %d\n%s", name, code, out)
		}
		for _, want := range tc.want {
			if !strings.Contains(out, want) {
				t.Errorf("%s: no %q in\n%s", name, want, out)
			}
		}
		if (name == "a machine of a hub" || name == "a fleet machine") && strings.Contains(out, "channel stable") {
			t.Errorf("%s: a channel is shown:\n%s", name, out)
		}
	}
	if out, code := runDoctorUpdate(t, `{}`, "--verbose"); code == 0 {
		t.Fatalf("an unknown flag was taken:\n%s", out)
	}
}

// doctor config says what is in force, where it is from and what to do, in both languages.
// Every state of an installation provider has words in both languages.
func TestDoctorConfigProviders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		one := func(id, state, more string) string {
			return `{"id":"` + id + `","title":{"en":"Gateway ` + id + `","ru":"Шлюз ` + id + `"},"state":"` + state + `"` + more + `}`
		}
		_, _ = w.Write([]byte(`{"source":"installation.yaml","hash":"3f9c1a2b","linked":true,"policyFile":"/etc/harnessly/policy.toml","settings":[{"key":"memory","value":"on","from":"machine","variable":"X"}],"providers":[` +
			strings.Join([]string{one("a", "applied", `,"locked":true`), one("b", "waiting", `,"secrets":["company-llm-key"]`), one("c", "off", ""),
				one("d", "policy", `,"policyUnset":true`), one("e", "agent", ""), one("f", "failed", `,"message":"bad address"`), one("g", "pending", "")}, ",") + `]}`))
	}))
	t.Cleanup(srv.Close)
	run := func(args ...string) (string, int) {
		env := map[string]string{"HARNESSLY_URL": srv.URL, "HARNESSLY_CLI_TOKEN": "tok"}
		var out bytes.Buffer
		code := Run(append([]string{"doctor", "config"}, args...), Env{Getenv: func(k string) string { return env[k] }, Stdout: &out, Stderr: &out, Home: t.TempDir()})
		return out.String(), code
	}
	for lang, wants := range map[string][]string{
		"en": {"providers.a  Gateway a (locked)\n  state: applied\n", "providers.b  Gateway b\n  state: waiting for the secret company-llm-key", "switched off by you",
			"/etc/harnessly/policy.toml has no `setup` line", "too old", "not applied: bad address", "not got to it yet"},
		"ru": {"providers.a  Шлюз a (закреплён)\n  состояние: подключён\n", "ждёт секрет company-llm-key", "выключен вами", "не разрешает настройку", "слишком старый", "не подключён: bad address", "ещё не дошла"},
	} {
		t.Setenv("RUNTIME_LOCALE", lang)
		out, code := run("providers")
		if code != 0 || strings.Contains(out, "machines.") {
			t.Errorf("%d %s", code, out)
		}
		for _, want := range wants {
			if !strings.Contains(out, want) {
				t.Errorf("no %q in\n%s", want, out)
			}
		}
		if all, _ := run(); !strings.Contains(all, out) || !strings.Contains(all, "machines.memory") {
			t.Errorf("without a key:\n%s", all)
		}
	}
	if out, code := run("providers.b", "--json"); code != 0 || !strings.Contains(out, `"company-llm-key"`) || strings.Contains(out, `"id":"a"`) || strings.Contains(out, `"memory"`) {
		t.Errorf("one provider: %d %s", code, out)
	}
	if out, code := run("providers.zzz"); code == 0 || !strings.Contains(out, "zzz") {
		t.Errorf("an unknown provider: %d %s", code, out)
	}
}

func TestDoctorConfigChecks(t *testing.T) {
	answer := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"source":"installation.yaml","hash":"3f9c1a2b","linked":true,"policyFile":"/etc/harnessly/policy.toml","settings":[{"key":"memory","value":"on","from":"machine","variable":"X"}]` + answer + `}`))
	}))
	t.Cleanup(srv.Close)
	run := func(args ...string) (string, int) {
		env := map[string]string{"HARNESSLY_URL": srv.URL, "HARNESSLY_CLI_TOKEN": "tok"}
		var out bytes.Buffer
		code := Run(append([]string{"doctor", "config"}, args...), Env{Getenv: func(k string) string { return env[k] }, Stdout: &out, Stderr: &out, Home: t.TempDir()})
		return out.String(), code
	}
	answer = `,"checks":[{"id":"vpn","title":{"en":"Company VPN","ru":"VPN компании"},"state":"failed","detail":"no tunnel","at":` + strconv.FormatInt(time.Now().Add(-time.Hour).UnixMilli(), 10) +
		`,"running":true},{"id":"slow","title":{"en":"Slow"},"state":"unfinished"},{"id":"ffmpeg","state":"words"},{"id":"linger","state":"hidden"}],"needsSetup":["checks"]`
	for lang, wants := range map[string][]string{
		"en": {"from: installation.yaml, hash 3f9c1a2b\n", "checks.vpn  Company VPN\n  state: not in order: no tunnel (1h0m", " ago), looking again now", "not finished yet", "checks.ffmpeg\n  state: a built-in check in"},
		"ru": {"checks.vpn  VPN компании\n  состояние: не в порядке: no tunnel (1h0m", " назад)", "ещё не закончилась", "скрытая установкой"},
	} {
		t.Setenv("RUNTIME_LOCALE", lang)
		out, code := run("checks")
		if code != 0 || strings.Contains(out, "machines.") {
			t.Errorf("%d %s", code, out)
		}
		for _, want := range wants {
			if !strings.Contains(out, want) {
				t.Errorf("no %q in\n%s", want, out)
			}
		}
	}
	t.Setenv("RUNTIME_LOCALE", "en")
	if out, code := run("checks.vpn", "--json"); code != 0 || !strings.Contains(out, "no tunnel") || strings.Contains(out, `"slow"`) || strings.Contains(out, `"memory"`) {
		t.Errorf("one check: %d %s", code, out)
	}
	if out, code := run("checks.zzz"); code == 0 || !strings.Contains(out, "zzz") {
		t.Errorf("an unknown check: %d %s", code, out)
	}
	for more, want := range map[string]string{
		`,"needsSetup":["checks"],"setupOff":true,"setupUnset":true`: "/etc/harnessly/policy.toml has no `setup` line",
		`,"needsSetup":["checks"],"setupOff":true`:                   "does not allow setup (/etc/harnessly/policy.toml)",
		`,"needsSetup":["checks"]`:                                   "too old",
		"":                                                           "declares no checks",
	} {
		answer = more
		if out, code := run("checks"); code != 0 || !strings.Contains(out, want) {
			t.Errorf("%s: %d %s", more, code, out)
		}
		if out, _ := run(); strings.Contains(out, want) != (more != "") {
			t.Errorf("%s, without a key: %s", more, out)
		}
	}
}

func TestDoctorConfig(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/cli/machine/config" || r.Header.Get("x-cli-token") != "tok" {
			w.WriteHeader(404)
			return
		}
		_, _ = w.Write([]byte(`{"source":"installation.yaml","hash":"3f9c1a2b","linked":true,"new":true,"policyFile":"/etc/harnessly/policy.toml","settings":[` +
			`{"key":"memory","value":"on","from":"installation","applied":true,"variable":"RUNTIME_MEMORY_SYNC_URL","installation":{"value":"on","from":"installation","applyTo":"new"}},` +
			`{"key":"messages","value":"off","from":"builtin","why":"policy_unmentioned","variable":"RUNTIME_PEER_RELAY_URL","installation":{"value":"on","from":"installation","locked":true,"applyTo":"new"}}]}`))
	}))
	t.Cleanup(srv.Close)
	run := func(args ...string) (string, int) {
		env := map[string]string{"HARNESSLY_URL": srv.URL, "HARNESSLY_CLI_TOKEN": "tok"}
		var out bytes.Buffer
		code := Run(append([]string{"doctor", "config"}, args...), Env{Getenv: func(k string) string { return env[k] }, Stdout: &out, Stderr: &out, Home: t.TempDir()})
		return out.String(), code
	}
	out, code := run()
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for _, want := range []string{
		"machines.memory = on\n  from:         installation default (installation.yaml, hash 3f9c1a2b)\n  machine:      no line of its own (RUNTIME_MEMORY_SYNC_URL)\n  applied:      yes\n",
		"machines.messages = off\n", "  wanted:       on, locked (installation)\n",
		"  not applied:  /etc/harnessly/policy.toml has no `peers` line. To allow it add: peers = true",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if out, code := run("machines.memory", "--json"); code != 0 || strings.Contains(out, `"messages"`) || !strings.Contains(out, `"memory"`) {
		t.Errorf("one key: %d %s", code, out)
	}
	if out, code := run("machines.memroy"); code != 2 || !strings.Contains(out, "machines.memory") {
		t.Errorf("an unknown key: %d %s", code, out)
	}
	if out, code := run("providers"); code != 0 || out != "the installation declares no model providers\n" {
		t.Errorf("no providers: %d %s", code, out)
	}
	t.Setenv("RUNTIME_LOCALE", "ru")
	if out, _ := run(); !strings.Contains(out, "нет строки `peers`") || !strings.Contains(out, "значение установки") {
		t.Errorf("in Russian:\n%s", out)
	}
}
