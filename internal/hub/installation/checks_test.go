package installation

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

const checksDocument = `schemaVersion: 1
checks:
  - id: vpn
    title: {en: Company VPN, ru: VPN компании}
    order: 10
    platforms: [linux]
    secrets: [vpn-token, "vault:shared/vpn#key"]
    check: |
      echo "no tunnel"
      exit 1
    fix:
      button: {en: Connect, ru: Подключить}
      script: |
        vpn up
  - {id: later, title: Later, hidden: true, check: "true"}
  - {id: ffmpeg, description: {en: From the company store}, button: Get it}
  - {id: linger, hidden: true}
`

func TestTheChecksOfADocument(t *testing.T) {
	d := parse(t, checksDocument)
	got := d.MachineChecks()
	if len(got) != 3 || got[0].ID != "vpn" || got[1].ID != "ffmpeg" || got[2].ID != "linger" || !got[2].Hidden {
		t.Fatalf("%+v", got)
	}
	vpn := got[0]
	if vpn.TimeoutSeconds != 10 || vpn.Fix == nil || vpn.Fix.TimeoutSeconds != 120 || vpn.Fix.Script != "vpn up\n" || vpn.Button.Ru != "Подключить" ||
		vpn.Check != "echo \"no tunnel\"\nexit 1\n" || !vpn.For("linux") || vpn.For("darwin") || !vpn.For("") {
		t.Errorf("%+v", vpn)
	}
	b := d.Block(Served{})
	if err := b.Validate(); err != nil || len(b.Checks) != 3 {
		t.Errorf("the block: %v, %d checks", err, len(b.Checks))
	}
	if (*Document)(nil).MachineChecks() != nil {
		t.Error("no document has checks")
	}
}

func TestEveryProblemOfTheChecks(t *testing.T) {
	long := "echo " + strings.Repeat("a b ", hubproto.MaxCheckScript/4)
	_, ps := Parse([]byte(`schemaVersion: 1
checks:
  - {id: no-title, check: "true"}
  - {id: no-script, title: No script}
  - id: no-button
    title: No button
    check: "true"
    fix:
      script: "true"
  - id: long
    title: Long
    check: `+long+`
  - {id: slow, title: Slow, timeoutSeconds: 31, check: "true", fix: {button: Go, timeoutSeconds: 601, script: " "}}
  - {id: plan9, title: Plan, platforms: [plan9], check: "true"}
  - id: ffmpeg
    check: "true"
    fix: {button: Go, script: "true"}
  - {id: apps_boundary, hidden: true}
  - {id: installation_deviation, hidden: true}
  - {id: local_bin_pth, hidden: true}
  - {id: tmx, hidden: true}
  - {id: brewed, title: Brewed, button: Go, check: brew list x, fix: {button: Go, script: "true"}}
  - {id: twice, title: Twice, secrets: [vpn-token, vpn_token, "a b"], check: "true"}
  - {id: ffmpeg, title: `+strings.Repeat("t ", 31)+`t, button: `+strings.Repeat("b ", 25)+`b, order: -1}
  - {id: nul, title: Nul, check: "a\0b"}
`), "installation.yaml")
	got := texts(ps)
	for _, want := range []string{
		`:3: checks[0].title: is required`,
		`:4: checks[1].check: is required`,
		`:9: checks[2].fix.button: is required`,
		`:12: checks[3].check: is longer than 16 KiB`,
		`:13: checks[4].timeoutSeconds: "31" is not a whole number from 1 to 30`,
		`:13: checks[4].fix.timeoutSeconds: "601" is not a whole number from 1 to 600`,
		`:13: checks[4].fix.script: is empty`,
		`:14: checks[5].platforms[0]: "plan9" is not a value of this field`,
		`:16: checks[6].check: "ffmpeg" is a built-in check: only its title, description, button, order and hidden can be written`,
		`:17: checks[6].fix: "ffmpeg" is a built-in check`,
		`:18: checks[7].hidden: "apps_boundary" cannot be hidden`,
		`:19: checks[8].hidden: "installation_deviation" cannot be hidden`,
		`:20: checks[9].id: "local_bin_pth" is not an id | did you mean the built-in check "local_bin_path"?`,
		`:21: checks[10].check: is required`,
		`did you mean the built-in check "tmux"?`,
		`:22: checks[11].check: calls brew`,
		`:22: checks[11].button: the button of your own check is written in fix`,
		`:23: checks[12].secrets[1]: a script gets it as VPN_TOKEN`,
		`:23: checks[12].secrets[2]: this is not the name of a secret`,
		`:24: checks[13].title:`,
		`:24: checks[13].button:`,
		`:24: checks[13].order:`,
		`:24: checks[13]: "ffmpeg" is there already: checks[6]`,
		`:25: checks[14].check: holds a NUL character`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in\n%.6000s", want, got)
		}
	}
	if d, _ := Parse([]byte("schemaVersion: 1\nchecks: [{id: mac, title: Mac, platforms: [darwin], check: brew list x}]\n"), "f"); d == nil {
		t.Error("brew is refused on macOS too")
	}
	many := "schemaVersion: 1\nchecks:\n"
	for i := range 33 {
		many += fmt.Sprintf("  - {id: c%d, title: C, check: 'true'}\n", i)
	}
	if d, _ := Parse([]byte(many), "f"); d != nil {
		t.Error("33 checks were taken")
	}
}

// A key in a script stops the hub; a long word may be a checksum and is a warning. Neither is ever printed.
func TestAKeyInAScript(t *testing.T) {
	key := "gh" + "p_" + strings.Repeat("Ab1", 8)
	sum := strings.Repeat("0a", 32)
	doc := func(script string) string {
		return "schemaVersion: 1\nchecks:\n  - id: a\n    title: A\n    check: |\n      " + script + "\n    fix: {button: Go, script: \"" + script + "\"}\n"
	}
	d, ps := Parse([]byte(doc("export TOKEN="+key)), "f")
	if got := texts(ps); d != nil || strings.Contains(got, key) || strings.Count(got, CodeSecret) != 2 || !strings.Contains(got, "f:5: checks[0].check: the script holds a key") {
		t.Errorf("a key:\n%s", strings.ReplaceAll(got, key, "<the key>"))
	}
	d, ps = Parse([]byte(doc("echo "+sum)), "f")
	if got := texts(ps); d == nil || strings.Contains(got, sum) || len(Errors(ps)) != 0 || len(Warnings(ps)) != 2 {
		t.Errorf("a checksum:\n%s", got)
	}
	es, err := d.Explain(Hub{}, "checks.a")
	if err != nil || len(es) != 1 || strings.Contains(es[0].Text(), sum) || !strings.Contains(es[0].Text(), "not shown") {
		t.Errorf("%v %+v", err, es)
	}
	// The script's words through an alias are a text again, and there they are a key.
	_, ps = Parse([]byte("schemaVersion: 1\nchecks:\n  - {id: a, check: &s "+sum+", title: *s}\n"), "f")
	if got := texts(Errors(ps)); !strings.Contains(got, CodeSecret) || strings.Contains(got, sum) {
		t.Errorf("an alias: %s", got)
	}
}

func TestExplainACheck(t *testing.T) {
	d := parse(t, checksDocument)
	es, err := d.Explain(Hub{}, "checks.vpn")
	if err != nil || len(es) != 1 {
		t.Fatal(es, err)
	}
	for _, want := range []string{"checks.vpn = shown", "installation.yaml:3", "VPN компании", "platforms: linux", "vpn-token", "vault:shared/vpn#key", "check, 10 s at most", `echo "no tunnel"`, "Подключить", "120 s at most", "vpn up", "allows setup"} {
		if !strings.Contains(es[0].Text(), want) {
			t.Errorf("no %q in\n%s", want, es[0].Text())
		}
	}
	for key, want := range map[string]string{"checks.later": "sent to no machine", "checks.linger": "checks.linger = hidden", "checks.ffmpeg": "Get it"} {
		if es, err := d.Explain(Hub{}, key); err != nil || len(es) != 1 || !strings.Contains(es[0].Text(), want) {
			t.Errorf("%s: %v %+v", key, err, es)
		}
	}
	if got := texts(d.Check(Hub{})); !strings.Contains(got, "checks[0]: its secret on the safe's server cannot be read") {
		t.Errorf("a vault reference without the safe's server: %s", got)
	}
}

// The section of the guide: its example is a good one, and every built-in id is named, the lasting ones apart.
func TestTheGuideOfTheChecks(t *testing.T) {
	for _, file := range []string{"../../../docs/hub/installation.md", "../../../docs/ru/hub/installation.md"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		_, example, _ := strings.Cut(string(raw), "```yaml\nchecks:\n")
		example, _, _ = strings.Cut(example, "```")
		if d, ps := Parse([]byte("schemaVersion: 1\nchecks:\n"+example), "f"); d == nil || len(d.Checks) != 2 || len(ps) > 0 {
			t.Errorf("%s: %s", file, texts(ps))
		}
		_, ids, _ := strings.Cut(string(raw), "```text\ntmux")
		ids, _, _ = strings.Cut("tmux"+ids, "```")
		free, lasting, _ := strings.Cut(ids, ":\n")
		for _, id := range hubproto.BuiltinChecks {
			if slices.Contains(strings.Fields(free), id) == hubproto.LastingCheck(id) || slices.Contains(strings.Fields(lasting), id) != hubproto.LastingCheck(id) {
				t.Errorf("%s: %s is not where it belongs", file, id)
			}
		}
	}
}
