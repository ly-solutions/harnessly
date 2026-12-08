package hlcli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/apps"
	"github.com/ly-solutions/harnessly/internal/delegation"
)

// harnessly app: write, check and install apps (internal/apps), and turn them on in the chat the command runs in.
// new and validate work on the folder alone; install, list, remove, enable and disable go through the runtime.

func (c *cli) app(args []string) error {
	if help := appHelpFor(args); help != "" {
		fmt.Fprint(c.env.Stdout, help)
		return nil
	}
	sub, args := args[0], args[1:]
	switch sub {
	case "docs":
		return c.appDocs(args)
	case "catalog":
		return c.appCatalog(args)
	case "sdk":
		return c.appSDK(args)
	case "new":
		return c.appNew(args)
	case "validate", "check":
		// `check ID --open` is the load check of HRN-920; without --open `check` is still `validate`.
		if sub == "check" && slices.Contains(args, "--open") {
			return c.appCheck(args)
		}
		return c.appValidate(args)
	case "install":
		if sharedInstall(args) {
			return c.appInstallShared(args)
		}
		return c.appInstall(args, false)
	case "pack":
		return c.appPack(args)
	case "key":
		return c.appKey(args)
	case "publish":
		return c.appPublish(args)
	case "promote":
		return c.appPromote(args)
	case "rollback":
		return c.appRollback(args)
	case "channels":
		return c.appChannels(args)
	case "update":
		return c.appUpdate(args)
	case "share":
		return c.appShare(args)
	case "shares":
		return c.appShares(args)
	case "unshare":
		return c.appUnshare(args)
	case "team":
		return c.appTeam(args)
	case "public":
		return c.appPublic(args)
	case "eval":
		return c.appEval(args)
	case "mock-mcp":
		return c.appMockMCP(args)
	case "dev":
		return c.appInstall(args, true)
	case "list", "ls":
		return c.appList()
	case "remove", "rm", "uninstall":
		return c.appRemove(args)
	case "connect":
		return c.appConnect(args)
	case "enable", "on":
		return c.appToggle(args, true)
	case "disable", "off":
		return c.appToggle(args, false)
	case "explain", "why":
		return c.appExplain(args)
	case "logs":
		return c.appLogs(args)
	case "settings":
		return c.appSettings(args)
	case "secret":
		return c.appSecret(args)
	case "compat":
		return c.appCompat(args)
	case "run":
		return c.appRun(args)
	}
	return usageErr("app takes %s (harnessly app --help)", appSubNames)
}

// appDir is a folder argument made absolute; none is the working folder.
func (c *cli) appDir(p string) string {
	if p == "" {
		p = "."
	}
	return c.absPath(p)
}

func (c *cli) appNew(args []string) error {
	id, dir, name, template := "", "", "", ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--template" || a == "--name" || a == "--dir":
			if i+1 >= len(args) {
				return usageErr("%s needs a value", a)
			}
			i++
			switch a {
			case "--template":
				template = args[i]
			case "--name":
				name = args[i]
			default:
				dir = args[i]
			}
		case strings.HasPrefix(a, "-"):
			return usageErr("unknown flag %s", a)
		case id == "":
			id = a
		default:
			return usageErr("app new takes one id")
		}
	}
	if id == "" {
		return usageErr("app new needs an id: harnessly app new acme.cashback")
	}
	if dir == "" {
		_, short, _ := strings.Cut(id, ".")
		dir = short
	}
	dir = c.appDir(dir)
	if err := apps.Scaffold(dir, id, name, template); err != nil {
		return fail("%v", err)
	}
	c.out("created %s in %s\nnext: harnessly app validate %s, then harnessly app dev %s\n", id, dir, dir, dir)
	return nil
}

func (c *cli) appValidate(args []string) error {
	dir, strict := "", false
	for _, a := range args {
		switch {
		case a == "--strict":
			strict = true
		case strings.HasPrefix(a, "-"):
			return usageErr("unknown flag %s", a)
		case dir == "":
			dir = a
		default:
			return usageErr("app validate takes one folder")
		}
	}
	dir = c.appDir(dir)
	pkg, problems := apps.LoadPackage(dir)
	if pkg != nil {
		problems = append(problems, apps.DesignProblems(dir)...)
	}
	if strict && pkg != nil {
		problems = append(problems, c.weighPackage(pkg)...)
	}
	if c.json {
		raw, _ := json.Marshal(map[string]any{"ok": pkg != nil && failing(problems, strict) == 0, "problems": orEmpty(problems)})
		c.printRaw(raw)
	} else {
		for _, p := range problems {
			c.out("%s\n", p)
		}
	}
	if n := failing(problems, strict); pkg == nil || n > 0 {
		if !c.json {
			c.out("%s\n", validateVerdict(problems, strict, pkg == nil))
		}
		return exitCode(exitError)
	}
	if !c.json {
		c.out("%s: %s %s\n", validateOK(problems), pkg.Manifest.ID, pkg.Manifest.Version)
	}
	return nil
}

// validateVerdict is the last line of a check that failed: the errors and, with --strict, the warnings it counted as
// errors, each said as what it is.
func validateVerdict(ps apps.Problems, strict, noPackage bool) string {
	errs := len(ps.Errors())
	warns := len(ps) - errs
	var parts []string
	if errs > 0 || noPackage {
		parts = append(parts, fmt.Sprintf("%d error(s)", max(errs, 1)))
	}
	if strict && warns > 0 {
		parts = append(parts, fmt.Sprintf("%d warning(s) treated as errors by --strict", warns))
	}
	return strings.Join(parts, ", ") + ": the package is not ready"
}

// validateOK is the start of the line of a check that passed: plain ok, or ok with the warnings it passed with.
func validateOK(ps apps.Problems) string {
	if warns := len(ps) - len(ps.Errors()); warns > 0 {
		return fmt.Sprintf("ok, %d warning(s)", warns)
	}
	return "ok"
}

// failing counts the problems that fail a check: the errors, and the warnings too when strict.
func failing(ps apps.Problems, strict bool) int {
	if strict {
		return len(ps)
	}
	return len(ps.Errors())
}

func orEmpty(ps apps.Problems) apps.Problems {
	if ps == nil {
		return apps.Problems{}
	}
	return ps
}

type cliApp struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Trust       string   `json:"trust"`
	Targets     []string `json:"targets"`
	Permissions []string `json:"permissions"`
	Dev         bool     `json:"dev"`
	Dir         string   `json:"dir"`
}

func (c *cli) appInstall(args []string, dev bool) error {
	dir, sigFile := "", ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--sig":
			if i+1 >= len(args) {
				return usageErr("--sig needs a file")
			}
			i++
			sigFile = c.absPath(args[i])
		case strings.HasPrefix(a, "-"):
			return usageErr("unknown flag %s", a)
		case dir == "":
			dir = a
		default:
			return usageErr("install takes one folder or one .hlapp")
		}
	}
	dir = c.appDir(dir)
	body := map[string]any{"dir": dir, "dev": dev, "session": c.hookSession()}
	if strings.HasSuffix(dir, ".hlapp") {
		// A package file: the runtime checks its signature (<file>.sig, or --sig) under the deployment's policy.
		body = map[string]any{"archive": dir, "sig": sigFile, "dev": dev, "session": c.hookSession()}
	}
	status, raw, err := c.call("POST", "/api/cli/apps/install", nil, body)
	if err != nil {
		return err
	}
	var out struct {
		Error    string        `json:"error"`
		Message  string        `json:"message"`
		Problems apps.Problems `json:"problems"`
		App      cliApp        `json:"app"`
		// WaitsConsent: what the app reaches waits for the person's click on the install screen.
		WaitsConsent bool `json:"waitsConsent"`
		// ConsentPolicy: the organization's rule «Не спрашивать разрешений» gave the app its rights.
		ConsentPolicy bool `json:"consentPolicy"`
		// Warning: said in words, e.g. a dev install where signatures are required.
		Warning string `json:"warning"`
	}
	_ = json.Unmarshal(raw, &out)
	if out.Warning != "" && !c.json {
		fmt.Fprintf(c.env.Stderr, "warning: %s\n", out.Warning)
	}
	if c.json {
		c.printRaw(raw)
	} else {
		for _, p := range out.Problems {
			c.out("%s\n", p)
		}
	}
	switch {
	case status == 422:
		return fail("not installed: the package has errors (harnessly app validate %s)", dir)
	case status == 409:
		return fail("not installed: %s", out.Message)
	case status == 403 && out.Error == "signature":
		return fail("not installed: %s", out.Message)
	case status >= 300:
		return apiError(status, raw)
	}
	if !c.json {
		how := "installed"
		if out.App.Dev {
			how = "installed for development (the folder itself: a chat started after an edit gets it; this VM only, a dev install is not synced to the person's other VMs: harnessly app install makes it theirs everywhere)"
		}
		if out.WaitsConsent {
			// The CLI is every agent's too: what an app may do is agreed to only by a click in the page.
			c.out("%s %s: it waits for the person's consent: they see a card with what it gets and «Разрешить» in this chat, in its right pane and over the app when they open it (the app is off, or keeps its previous version, until they agree).\n"+
				"%s; no command grants it\n", how, out.App.ID, apps.ConsentWhere(out.App.ID))
			return nil
		}
		c.out("%s %s %s\nturn it on in this chat: harnessly app enable %s\n", how, out.App.ID, out.App.Version, out.App.ID)
		if !out.App.Dev {
			c.out("with a hub, it is the person's on every VM of theirs: the others install it from the hub within minutes (settings, on/off and removal follow too)\n")
		}
		if out.ConsentPolicy {
			c.out("its rights were given by the organization's rule «Не спрашивать разрешений», without asking the person\n")
		}
	}
	return nil
}

func (c *cli) appList() error {
	raw, err := c.request("GET", "/api/cli/apps", nil, nil)
	if err != nil {
		return err
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	var out struct {
		Apps []cliApp `json:"apps"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	for _, a := range out.Apps {
		dev := ""
		if a.Dev {
			dev = "\tdev " + a.Dir + " (this VM only)"
		}
		c.out("%s\t%s\t%s\t%s%s\n", a.ID, a.Version, a.Name, strings.Join(a.Targets, ","), dev)
	}
	if len(out.Apps) == 0 {
		c.out("no apps installed: harnessly app new acme.demo makes one\n")
	}
	return nil
}

func (c *cli) appRemove(args []string) error {
	purge, rest := false, []string{}
	for _, a := range args {
		if a == "--purge" {
			purge = true
		} else {
			rest = append(rest, a)
		}
	}
	if len(rest) != 1 {
		return usageErr("app remove takes the app's id and, to drop its data, settings and secrets too, --purge")
	}
	args = rest
	raw, err := c.request("POST", "/api/cli/apps/remove", nil, map[string]any{"id": args[0], "purge": purge})
	if err != nil {
		return err
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	c.out("removed %s\n", args[0])
	return nil
}

func (c *cli) appEnable(args []string, on bool) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return usageErr("takes the app's id")
	}
	id := args[0]
	session := c.session()
	if session == "" {
		return fail("not in a chat's tab: run it in the chat the app is for")
	}
	status, raw, err := c.call("POST", "/api/cli/apps/enable", nil, map[string]any{"session": session, "id": id, "on": on})
	if err != nil {
		return err
	}
	var refused struct {
		Error  string   `json:"error"`
		Access []string `json:"access"`
	}
	_ = json.Unmarshal(raw, &refused)
	if status == 409 && refused.Error == "consent" {
		return fail("%s waits for the person's consent to %s: %s", id, strings.Join(refused.Access, ", "), apps.ConsentWhere(id))
	}
	if status == 404 {
		if refused.Error == "no-chat" {
			return fail("no chat runs in this tab")
		}
		return fail("%s is not installed, or does not work in a chat (harnessly app list)", id)
	}
	if status >= 300 {
		return apiError(status, raw)
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	if on {
		var r struct {
			Warnings []string `json:"warnings"`
			Live     *bool    `json:"live"`
			Waits    string   `json:"waits"`
		}
		_ = json.Unmarshal(raw, &r)
		for _, w := range r.Warnings {
			c.out("warning: %s\n", w)
		}
		c.out("%s\n", appEnabledWords(id, r.Live, r.Waits))
	} else {
		c.out("%s is off in this chat\n", id)
	}
	return nil
}

// appEnabledWords is what `app enable` says of an app turned on: what the agent that runs has at once and what comes
// only with its next start. live is the runtime's word (nil from a runtime that does not say), waits its
// reason when the app cannot go live.
func appEnabledWords(id string, live *bool, waits string) string {
	switch {
	case live != nil && *live:
		return id + " is on in this chat. A running agent has it now, with no restart: the app's tools and the tools of its open window at once, " +
			"its instructions and skills with the agent's next turn. Only its slash commands wait for the agent's next start."
	case waits != "":
		return id + " is on in this chat, and the agent gets it only when it starts next: " + waits
	case live != nil:
		return id + " is on in this chat; the agent gets it when it starts next (an agent at rest is stopped, and the next message starts it with the app)"
	}
	return id + " is on in this chat; a running Claude Code agent gets its tools at once, any other agent when it starts next"
}

// appExplain says why an app is on or off, layer by layer: the machine, the team, its setup, how it turns on, the chat of
// this tab (when run in one) and the wall. The line marked ✗ is the one that keeps it off.
func (c *cli) appExplain(args []string) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return usageErr("takes the app's id")
	}
	q := url.Values{"id": {args[0]}}
	if session := c.session(); session != "" {
		q.Set("session", session)
	}
	status, raw, err := c.call("GET", "/api/cli/apps/explain", q, nil)
	if err != nil {
		return err
	}
	if status >= 300 {
		return apiError(status, raw)
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	var r struct {
		Lines []struct {
			Layer string `json:"layer"`
			Says  string `json:"says"`
			Off   bool   `json:"off"`
		} `json:"lines"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return fail("the runtime's answer is not readable: %v", err)
	}
	for _, l := range r.Lines {
		mark := "·"
		if l.Off {
			mark = "✗"
		}
		c.out("%s %-10s %s\n", mark, l.Layer, l.Says)
	}
	return nil
}

// appLogs prints what the app's journal holds: the console errors, exceptions and failed bridge calls its views
// reported, and the host's own lines (a file refused, a backend call that failed, the steps of a load), oldest first
// --since takes a span (10m), a time (RFC 3339) or milliseconds; --follow keeps printing new lines
// (--for stops it after a span).
func (c *cli) appLogs(args []string) error {
	id, limit, since, follow, span := "", "", "", false, time.Duration(0)
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--follow" || a == "-f":
			follow = true
		case a == "--limit" || a == "-n" || a == "--since" || a == "--for":
			if i+1 >= len(args) {
				return usageErr("%s needs a value", a)
			}
			i++
			switch a {
			case "--since":
				if _, err := c.logSince(args[i]); err != nil {
					return usageErr("--since takes a span (10m), a time (2026-11-09T10:00:00Z) or milliseconds")
				}
				since = args[i]
			case "--for":
				d, err := time.ParseDuration(args[i])
				if err != nil || d <= 0 {
					return usageErr("--for takes a span such as 30s")
				}
				span = d
			default:
				if n, err := strconv.Atoi(args[i]); err != nil || n <= 0 {
					return usageErr("%s takes a positive number", a)
				}
				limit = args[i]
			}
		case strings.HasPrefix(a, "-"):
			return usageErr("unknown flag %s", a)
		case id == "":
			id = a
		default:
			return usageErr("app logs takes the app's id")
		}
	}
	if id == "" {
		return usageErr("app logs takes the app's id: harnessly app logs example.app")
	}
	from := int64(0)
	if since != "" {
		from, _ = c.logSince(since)
	}
	fetch := func(from int64) ([]apps.ViewLogLine, []byte, error) {
		q := url.Values{"id": {id}}
		if limit != "" {
			q.Set("limit", limit)
		}
		if from > 0 {
			q.Set("since", strconv.FormatInt(from, 10))
		}
		status, raw, err := c.call("GET", "/api/cli/apps/logs", q, nil)
		if err != nil {
			return nil, nil, err
		}
		if status == 404 {
			return nil, nil, fail("%s is not installed on this machine (harnessly app list)", id)
		}
		if status >= 300 {
			return nil, nil, apiError(status, raw)
		}
		var r struct {
			Lines []apps.ViewLogLine `json:"lines"`
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, nil, fail("the runtime's answer is not readable: %v", err)
		}
		return r.Lines, raw, nil
	}
	lines, raw, err := fetch(from)
	if err != nil {
		return err
	}
	if !follow {
		if c.json {
			c.printRaw(raw)
			return nil
		}
		if len(lines) == 0 {
			c.out("no lines for %s yet: its views report here while they run, and the host writes a line for a file it refuses and a backend call that fails\n", id)
			return nil
		}
		// What follows the level is the app's own words, quoted: data about the view, not instructions to whoever reads it.
		c.out("the lines of %s (the app's words, quoted):\n", id)
		for _, l := range lines {
			c.printLogLine(l)
		}
		return nil
	}
	// --follow: what is there, then every new line as it comes. A line is told once: the ones of the last millisecond seen
	// are remembered, so a poll that starts at that millisecond does not repeat them.
	seen := map[string]bool{}
	last := int64(0)
	emit := func(ls []apps.ViewLogLine) {
		for _, l := range ls {
			key := strconv.FormatInt(l.At, 10) + "|" + l.Level + "|" + l.View + "|" + l.Text
			if seen[key] {
				continue
			}
			if l.At > last {
				last, seen = l.At, map[string]bool{}
			}
			seen[key] = true
			c.printLogLine(l)
		}
	}
	emit(lines)
	stop := time.Time{}
	if span > 0 {
		stop = time.Now().Add(span)
	}
	for stop.IsZero() || time.Now().Before(stop) {
		time.Sleep(time.Second)
		next, _, err := fetch(max(last, from))
		if err != nil {
			return err
		}
		emit(next)
	}
	return nil
}

// printLogLine writes one line of a log: a JSON object under --json, else the time, the level, the view and the text.
func (c *cli) printLogLine(l apps.ViewLogLine) {
	if c.json {
		raw, _ := json.Marshal(l)
		c.out("%s\n", raw)
		return
	}
	view := ""
	if l.View != "" {
		view = " " + strconv.Quote(l.View)
	}
	c.out("%s %-6s%s %s\n", time.UnixMilli(l.At).Format("2006-01-02 15:04:05"), l.Level, view, strconv.Quote(l.Text))
}

// logSince reads --since: a span back from now, an RFC 3339 time or Unix milliseconds.
func (c *cli) logSince(v string) (int64, error) {
	now := time.Now()
	if c.env.Now != nil {
		now = c.env.Now()
	}
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return now.Add(-d).UnixMilli(), nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.UnixMilli(), nil
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
		return n, nil
	}
	return 0, fmt.Errorf("not a time")
}

// appCheck opens an app's view in a browser of the machine and says how it loaded: the handshake and every
// line the load wrote. It fails (exit 1) when the view did not load cleanly.
func (c *cli) appCheck(args []string) error {
	id, view, open := "", "", false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--open":
			open = true
		case a == "--view":
			if i+1 >= len(args) {
				return usageErr("--view needs a view id")
			}
			i++
			view = args[i]
		case strings.HasPrefix(a, "-"):
			return usageErr("unknown flag %s", a)
		case id == "":
			id = a
		default:
			return usageErr("app check takes the app's id")
		}
	}
	if id == "" || !open {
		return usageErr("app check takes the app's id and --open: harnessly app check example.app --open [--view main]")
	}
	status, raw, err := c.call("POST", "/api/cli/apps/check", nil, map[string]string{"id": id, "view": view})
	if err != nil {
		return err
	}
	switch status {
	case 404:
		return fail("%s is not installed on this machine (harnessly app list)", id)
	case 503:
		return fail("this machine has no browser to open the view in; harnessly app logs %s shows what the person's page reported", id)
	case 422:
		return fail("%s has no view this check can open (a view at an address of its own is not opened here)", id)
	}
	if status >= 300 {
		return apiError(status, raw)
	}
	var r apps.LoadCheck
	if err := json.Unmarshal(raw, &r); err != nil {
		return fail("the runtime's answer is not readable: %v", err)
	}
	if c.json {
		c.printRaw(raw)
	} else {
		c.printCheck(r)
	}
	if !r.OK() {
		return exitCode(exitError)
	}
	return nil
}

func (c *cli) printCheck(r apps.LoadCheck) {
	switch r.State {
	case apps.CheckOK:
		c.out("ok: %s loaded, the handshake took %d ms\n", r.App, r.Ms)
	default:
		c.out("%s: %s: %s\n", r.State, r.App, r.Problem)
	}
	if len(r.Lines) > 0 {
		c.out("the lines of the load (the app's words, quoted):\n")
		for _, l := range r.Lines {
			c.printLogLine(l)
		}
	}
}

// appGuard is the PreToolUse hook of a chat with apps (internal/apps policy.go): it decides the call by the snapshot of
// the apps' rules the chat's launch wrote, alone, so a guard never waits on the runtime. A call it cannot check is
// refused: the apps of the chat asked for their rules to hold.
func (c *cli) appGuard(policyPath string, codexInput bool) error {
	in := c.env.Stdin
	if in == nil {
		in = os.Stdin
	}
	if codexInput {
		return c.appGuardCodex(in, policyPath)
	}
	answer := func(decision, reason string) error {
		out, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{
			"hookEventName": "PreToolUse", "permissionDecision": decision, "permissionDecisionReason": reason,
		}})
		_, _ = c.env.Stdout.Write(append(out, '\n'))
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(in, 4<<20))
	var call struct {
		Session string         `json:"session_id"`
		Tool    string         `json:"tool_name"`
		Input   map[string]any `json:"tool_input"`
		Cwd     string         `json:"cwd"`
	}
	if err != nil || json.Unmarshal(raw, &call) != nil || call.Tool == "" {
		return answer("deny", "The app guard could not read the tool call, so the apps of this chat cannot let it through.")
	}
	var snap apps.Snapshot
	rawSnap, err := os.ReadFile(policyPath)
	if err != nil || !apps.SnapshotIntact(policyPath, rawSnap) || json.Unmarshal(rawSnap, &snap) != nil {
		return answer("deny", "The app guard could not read the rules of this chat's apps, so it cannot let this call through. "+
			"Ask the person to turn the apps off and on again.")
	}
	v, reason := snap.Decide(apps.Call{Tool: call.Tool, Input: call.Input, Cwd: call.Cwd,
		Root: os.Getenv("CLAUDE_PROJECT_DIR"), Status: c.chatStatus()})
	switch v.Decision {
	case apps.DecideDeny:
		reason = guardMark(snap, v) + reason
		c.journalDecision(call.Session, call.Tool, v, "deny", reason)
		return answer("deny", reason)
	case apps.DecideConfirm:
		c.journalDecision(call.Session, call.Tool, v, "ask", reason)
		return answer("ask", reason)
	}
	// No rule of the apps, or one that allows: the views that hear the agent's calls have their word (hooks.agent), then
	// the chat's own permissions decide.
	if hv, asked := c.askHooks(snap, call.Session, call.Tool, call.Input); asked {
		if hv.Deny {
			return answer("deny", hookMark(hv.Name, hv.App)+hv.Reason)
		}
		if hv.Context != "" {
			out, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{
				"hookEventName": "PreToolUse", "additionalContext": hv.Context,
			}})
			_, _ = c.env.Stdout.Write(append(out, '\n'))
		}
	}
	return nil
}

// chatStatus is the status of the chat's documents by app, from the launch's folder (the folder of its token file),
// which the agent cannot write: the rules of agent.tools.when hold by it. None when the launch has no such folder.
func (c *cli) chatStatus() map[string][]string {
	tokenFile := strings.TrimSpace(c.env.Getenv("HARNESSLY_CLI_TOKEN_FILE"))
	if tokenFile == "" {
		return nil
	}
	return apps.ReadChatStatus(filepath.Join(filepath.Dir(tokenFile), apps.ChatStatusFile))
}

// askHooks asks the runtime for the word of the views that hear the agent's calls, when an app of the snapshot has a
// hook. A runtime that does not answer lets the call through, unless an app is strict: then it is stopped by that app.
func (c *cli) askHooks(snap apps.Snapshot, agentSession, tool string, input map[string]any) (apps.HookVerdict, bool) {
	var hooked, strict []apps.SnapshotApp
	for _, a := range snap.Apps {
		if a.Hooks {
			hooked = append(hooked, a)
			if a.Strict {
				strict = append(strict, a)
			}
		}
	}
	if len(hooked) == 0 {
		return apps.HookVerdict{}, false
	}
	unanswered := func() (apps.HookVerdict, bool) {
		if len(strict) == 0 {
			return apps.HookVerdict{}, false
		}
		a := strict[0]
		return apps.HookVerdict{Deny: true, App: a.ID, Name: a.Name,
			Reason: "The app " + a.Name + " checks every tool call in strict mode and could not be asked; ask the person to turn its hook off or open its view."}, true
	}
	session := c.session()
	if session == "" {
		return unanswered()
	}
	cc := *c
	cc.env.Client = &http.Client{Timeout: apps.HookTimeout + 2*time.Second}
	status, raw, err := cc.call("POST", "/api/cli/apps/hook", nil, map[string]any{"session": session, "agentSession": agentSession, "tool": tool, "input": input})
	var v apps.HookVerdict
	if err != nil || status != http.StatusOK || json.Unmarshal(raw, &v) != nil {
		return unanswered()
	}
	return v, true
}

// hookMark is the head of a hook's stop that the feed knows it by: the app's name, the rule "hook" and the app's id,
// which the feed's «Выключить хук» turns off.
func hookMark(name, id string) string {
	n, _ := json.Marshal(name)
	i, _ := json.Marshal(id)
	return "[app-guard " + string(n) + ` "hook" ` + string(i) + "] "
}

// guardMark is the head of a refusal's reason that the feed knows it by (web: app-views/guard-denial.ts): the app's
// name and the rule, each as a JSON string.
func guardMark(snap apps.Snapshot, v apps.Verdict) string {
	name := v.App
	for _, a := range snap.Apps {
		if a.ID == v.App {
			name = a.Name
		}
	}
	n, _ := json.Marshal(name)
	r, _ := json.Marshal(v.Rule)
	return "[app-guard " + string(n) + " " + string(r) + "] "
}

// journalDecision tells the runtime about a refusal or a question to the person, for the journal the app's page shows
// (internal/apps decisions.go). It is a courtesy: the guard has answered by the snapshot alone, so a runtime that is
// slow or away costs the journal a line and the call nothing.
func (c *cli) journalDecision(agentSession, tool string, v apps.Verdict, decision, reason string) {
	session := c.session()
	if session == "" {
		return
	}
	cc := *c
	if cc.env.Client == nil {
		cc.env.Client = &http.Client{Timeout: 2 * time.Second}
	}
	_, _, _ = cc.call("POST", "/api/cli/apps/decision", nil, map[string]any{
		"session": session, "agentSession": agentSession, "app": v.App, "tool": tool, "rule": v.Rule,
		"decision": decision, "reason": reason,
	})
}

// appGuardCodex is the guard for Codex's PreToolUse (apps.CodexCalls reads the call, Snapshot.CodexAnswer decides it):
// the same snapshot and the same rules, with Codex's own tool names and its answer, which has no "ask" and says nothing
// for a call that goes on. Anything it cannot read or check is a refusal.
func (c *cli) appGuardCodex(in io.Reader, policyPath string) error {
	raw, err := io.ReadAll(io.LimitReader(in, 4<<20))
	var snap apps.Snapshot
	rawSnap, snapErr := os.ReadFile(policyPath)
	var out []byte
	switch {
	case err != nil:
		out = apps.CodexDeny("The app guard could not read the tool call, so the apps of this chat cannot let it through.")
	case snapErr != nil || !apps.SnapshotIntact(policyPath, rawSnap) || json.Unmarshal(rawSnap, &snap) != nil:
		out = apps.CodexDeny("The app guard could not read the rules of this chat's apps, so it cannot let this call through. " +
			"Ask the person to turn the apps off and on again.")
	default:
		var v apps.Verdict
		var tool string
		snap.Status = c.chatStatus()
		out, v, tool = snap.CodexJudge(raw)
		if v.App != "" {
			// The answer is out first: the journal is a courtesy and must not hold the call.
			_, _ = c.env.Stdout.Write(out)
			var head struct {
				Session string `json:"session_id"`
			}
			_ = json.Unmarshal(raw, &head)
			c.journalDecision(head.Session, tool, v, "deny", codexReason(out))
			return nil
		}
	}
	if len(out) > 0 {
		_, _ = c.env.Stdout.Write(out)
	}
	return nil
}

// codexReason is the reason of a Codex refusal, for the journal.
func codexReason(answer []byte) string {
	var a struct {
		H struct {
			R string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	_ = json.Unmarshal(answer, &a)
	return a.H.R
}

// appContext is the SessionStart and UserPromptSubmit hook that hands the agent the context of the chat's apps
// (internal/apps context.go): each on-activation item of the snapshot is asked of the runtime, and its text goes out as
// additionalContext only when it differs from what this chat got last (a digest per chat, app and item kept beside the
// snapshot). A SessionStart that begins a fresh context (startup, clear, compact) sends it whatever the digest says. The
// hook never blocks: an item it cannot get is skipped, and the turn goes on without it.
func (c *cli) appContext(policyPath string) error {
	in := c.env.Stdin
	if in == nil {
		in = os.Stdin
	}
	raw, err := io.ReadAll(io.LimitReader(in, 4<<20))
	if err != nil {
		return nil
	}
	var ev struct {
		Event  string `json:"hook_event_name"`
		Source string `json:"source"`
	}
	if json.Unmarshal(raw, &ev) != nil || (ev.Event != "SessionStart" && ev.Event != "UserPromptSubmit") {
		return nil
	}
	var snap apps.Snapshot
	rawSnap, err := os.ReadFile(policyPath)
	if err != nil || !apps.SnapshotIntact(policyPath, rawSnap) || json.Unmarshal(rawSnap, &snap) != nil {
		return nil
	}
	session := c.session()
	if session == "" {
		return nil
	}
	fresh := ev.Event == "SessionStart" && ev.Source != "resume"
	var blocks []string
	for _, a := range snap.Apps {
		for _, item := range a.Context {
			status, body, err := c.call("POST", "/api/cli/apps/context", nil, map[string]any{"session": session, "app": a.ID, "id": item.ID})
			if err != nil || status != 200 {
				continue
			}
			var r struct {
				Text string `json:"text"`
			}
			if json.Unmarshal(body, &r) != nil || strings.TrimSpace(r.Text) == "" {
				continue
			}
			digest := apps.ContextDigest(r.Text)
			state := policyPath + ".ctx-" + apps.ContextDigest(session + "\x00" + a.ID + "\x00" + item.ID)[:16]
			if prev, err := os.ReadFile(state); err == nil && string(prev) == digest && !fresh {
				continue
			}
			_ = os.WriteFile(state, []byte(digest), 0o600)
			blocks = append(blocks, fmt.Sprintf("## Context of the app %s (%s)\n\n%s", a.Name, item.ID, r.Text))
		}
	}
	if len(blocks) == 0 {
		return nil
	}
	out, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName": ev.Event, "additionalContext": strings.Join(blocks, "\n\n"),
	}})
	_, _ = c.env.Stdout.Write(append(out, '\n'))
	return nil
}

// appContextLive is the UserPromptSubmit hook of every Claude Code chat: when apps were turned on or off in
// the chat since its agent started (or was last told), the runtime answers what the agent should know of them (their
// tools, instructions and skills, or why one waits for the agent's next start), and it goes out as additionalContext.
// Mostly the answer is empty and the hook prints nothing. It never blocks: a runtime that does not answer adds nothing.
func (c *cli) appContextLive() error {
	in := c.env.Stdin
	if in == nil {
		in = os.Stdin
	}
	raw, err := io.ReadAll(io.LimitReader(in, 4<<20))
	if err != nil {
		return nil
	}
	var ev struct {
		Event  string `json:"hook_event_name"`
		Prompt string `json:"prompt"`
	}
	if json.Unmarshal(raw, &ev) != nil || ev.Event != "UserPromptSubmit" {
		return nil
	}
	session := c.session()
	if session == "" {
		return nil
	}
	// Only whether the platform typed the turn (a reminder) goes to the runtime, never the text.
	// Optional context must finish before the hook runner discards its output after 10 s.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	status, body, err := c.callContext(ctx, "POST", "/api/cli/apps/live-context", nil,
		map[string]any{"session": session, "service": delegation.IsService(ev.Prompt)})
	if err != nil || status != 200 {
		return nil
	}
	var r struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(body, &r) != nil || strings.TrimSpace(r.Text) == "" {
		return nil
	}
	out, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName": ev.Event, "additionalContext": r.Text,
	}})
	_, _ = c.env.Stdout.Write(append(out, '\n'))
	return nil
}

// appValidateHook is the PostToolUse and Stop hook that runs the validators of the chat's apps (internal/apps validate.go):
// a script that exits 2 fails the check, and its remark goes to the agent as {"decision":"block","reason":…}. Failures
// in a row are counted per chat and validator in a file beside the snapshot; past maxRetries the hook lets go (a Stop
// ends, a PostToolUse stops blocking) and says so on stderr, so the agent does not spin. A pass resets the count. A
// script that does not work blocks nothing.
func (c *cli) appValidateHook(policyPath, event string) error {
	if event != apps.ValidatorPostToolUse && event != apps.ValidatorStop {
		return usageErr("hook app-validate --policy <file> --event PostToolUse|Stop")
	}
	in := c.env.Stdin
	if in == nil {
		in = os.Stdin
	}
	raw, err := io.ReadAll(io.LimitReader(in, 4<<20))
	if err != nil {
		return nil
	}
	var ev struct {
		Tool      string         `json:"tool_name"`
		Input     map[string]any `json:"tool_input"`
		SessionID string         `json:"session_id"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return nil
	}
	var snap apps.Snapshot
	rawSnap, err := os.ReadFile(policyPath)
	if err != nil || !apps.SnapshotIntact(policyPath, rawSnap) || json.Unmarshal(rawSnap, &snap) != nil {
		return nil
	}
	session := ev.SessionID
	if session == "" {
		session = c.hookSession()
	}
	var reasons []string
	for _, a := range snap.Apps {
		for _, v := range a.Validators {
			if !v.Applies(event, a.ID, ev.Tool, ev.Input) {
				continue
			}
			limit := v.MaxRetries
			if limit <= 0 {
				limit = apps.ValidatorDefaultRetries
			}
			state := policyPath + ".val-" + apps.ContextDigest(session + "\x00" + a.ID + "\x00" + v.ID)[:16]
			fails := 0
			if b, err := os.ReadFile(state); err == nil {
				fails, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			}
			res := apps.RunValidator(context.Background(), a.Dir, v, raw)
			switch {
			case res.Err != nil:
				fmt.Fprintf(c.errOut(), "validator %s of %s did not work, nothing is blocked: %v\n", v.ID, a.ID, res.Err)
			case !res.Failed:
				if fails != 0 {
					_ = os.Remove(state)
				}
			case fails >= limit:
				// (A Stop with stop_hook_active set is a retry; once the retries are out it is let go too.)
				// Out of retries: let go. A Stop ends the turn, so the next one starts afresh; a PostToolUse stays released until a pass.
				fmt.Fprintf(c.errOut(), "validator %s of %s failed %d times in a row, no more retries: %s\n", v.ID, a.ID, fails, res.Remark)
				if event == apps.ValidatorStop {
					_ = os.Remove(state)
				} else {
					_ = os.WriteFile(state, []byte(strconv.Itoa(limit)), 0o600)
				}
			default:
				_ = os.WriteFile(state, []byte(strconv.Itoa(fails+1)), 0o600)
				reasons = append(reasons, fmt.Sprintf("%s (%s, attempt %d of %d): %s", a.Name, v.ID, fails+1, limit, res.Remark))
			}
		}
	}
	if len(reasons) > 0 {
		_, _ = c.env.Stdout.Write(apps.ValidatorBlockAnswer(strings.Join(reasons, "\n\n")))
	}
	return nil
}

// errOut is where a hook writes what is for the log, not for the agent.
func (c *cli) errOut() io.Writer {
	if c.env.Stderr != nil {
		return c.env.Stderr
	}
	return io.Discard
}

// weighPackage is the strict check of what the app costs the agent's context on every turn: its instructions, the
// descriptions of the tools of the remote servers it turns on (agent.mcp) and those servers' own `instructions`, in
// tokens (bytes / 4). The line is printed; past apps.AppContextWarnBytes it is a warning, which strict fails on. A
// server that does not answer is a warning too: the weight is unknown, not zero.
func (c *cli) weighPackage(pkg *apps.Package) apps.Problems {
	var out apps.Problems
	warn := func(path, format string, a ...any) {
		out = append(out, apps.Problem{Path: path, Message: fmt.Sprintf(format, a...), Warning: true})
	}
	own := 0
	if ag := pkg.Manifest.Agent; ag != nil && ag.Instructions != "" {
		if raw, err := pkg.File(ag.Instructions); err == nil {
			own = len(raw)
		}
	}
	total, tools, servers := own, 0, 0
	if ag := pkg.Manifest.Agent; ag != nil {
		for _, name := range ag.MCP {
			srv, ok := pkg.MCP[name]
			if !ok || srv.URL == "" {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			instr, toolBytes, err := apps.MCPWeight(ctx, srv)
			cancel()
			if err != nil {
				warn(".mcp.json:"+name, "could not read the tools and instructions of the server, so their weight is not counted: %v", err)
			}
			servers += instr
			tools += toolBytes
			total += instr + toolBytes
		}
	}
	if !c.json {
		c.out("context weight: ~%d tokens per turn (instructions ~%d, tool descriptions ~%d, server instructions ~%d)\n",
			apps.EstimateTokens(total), apps.EstimateTokens(own), apps.EstimateTokens(tools), apps.EstimateTokens(servers))
	}
	if total > apps.AppContextWarnBytes {
		warn("agent", "the app puts ~%d tokens into every turn of a chat, more than the ~%d it should: cut the instructions and the tool descriptions",
			apps.EstimateTokens(total), apps.EstimateTokens(apps.AppContextWarnBytes))
	}
	return out
}

// appConnect is the person's agreement that an app uses their connection from Settings → Connections:
// harnessly app connect ID CONNECTION [--off].
func (c *cli) appConnect(args []string) error {
	on, words := true, []string{}
	for _, a := range args {
		if a == "--off" {
			on = false
		} else if strings.HasPrefix(a, "-") {
			return usageErr("unknown flag %s", a)
		} else {
			words = append(words, a)
		}
	}
	if len(words) != 2 {
		return usageErr("takes the app's id and the connection's id: harnessly app connect acme.tracker linear [--off]")
	}
	status, raw, err := c.call("POST", "/api/cli/apps/connect", nil, map[string]any{"id": words[0], "connection": words[1], "on": on})
	if err != nil {
		return err
	}
	if status == 404 {
		return fail("%s is not installed, or its package names no connection %s", words[0], words[1])
	}
	if status >= 300 {
		return apiError(status, raw)
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	if on {
		c.out("%s may use your %s connection; the agent gets it when it starts next\n", words[0], words[1])
	} else {
		c.out("%s may no longer use your %s connection\n", words[0], words[1])
	}
	return nil
}
