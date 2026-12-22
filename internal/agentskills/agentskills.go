// Package agentskills installs the skills agents use in a harnessly workspace, for both Claude Code and Codex: the
// workspace skill (the harnessly command), the skill for writing apps, the boards skill when a boards server is configured, and the artifacts skill
// when an artifacts catalog is. The skills are the vendored files of skills.Upstream.
//
// Nothing of the person's own is touched. Everything lands in folders named for harnessly:
//
//	<data folder>/agent-skills/claude         a Claude Code plugin, loaded with --plugin-dir (skills are harnessly:<name>)
//	<codex home>/skills/harnessly/<name>      Codex user skills
//	<data folder>/agent-skills/tools          the artifacts command line client
//	<bin folder>/{artifacts,boards}           launchers on the PATH of the agents' shells
//	<bin folder>/{go,vitest,tsc,…}            launchers of heavy checks (internal/heavy)
//
// Each root keeps a manifest of what was written. A file is rewritten only when it is unchanged since harnessly wrote
// it; one the person made or edited stays, and is reported. A skill that is no longer wanted (its server was removed)
// is deleted from the manifest's files only. Running it again with nothing new writes nothing.
package agentskills

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ly-solutions/harnessly/internal/automationdef"
	"github.com/ly-solutions/harnessly/internal/heavy"
	"github.com/ly-solutions/harnessly/skills"
)

// Options says where the skills go and which are wanted.
type Options struct {
	// DataDir is the runtime's data folder; CodexHome Codex's ($CODEX_HOME, else ~/.codex); AntigravityConfigDir
	// Antigravity's (~/.gemini/config); BinDir the folder of launchers on the agents' PATH ("" installs none: the
	// helpers are then only next to their skills).
	DataDir, CodexHome, AntigravityConfigDir, BinDir string
	// Harnessly is the harnessly executable to link as <BinDir>/harnessly when nothing is there; "" links none.
	Harnessly string
	// Heavy puts the launchers of heavy checks (go, vitest, playwright, tsc, eslint, npx) into BinDir: they run the tool
	// through `harnessly heavy`, which shares the machine's few slots between agents. It needs Harnessly.
	Heavy bool
	// Boards and Artifacts say whether those servers are configured.
	Boards, Artifacts bool
	// Documents is how an agent publishes a document here: DocumentsHub, DocumentsUnknown, DocumentsCatalog, "" for a workspace without them.
	Documents string
	// MCPServer is the name the runtime's MCP server has for the agents (RUNTIME_MCP_SERVER); "" is harnessly. The
	// browser-operator subagent lists the browser tools by it.
	MCPServer string
	// Source is the skills' files; nil is skills.Upstream.
	Source fs.FS
}

// Result lists what a run did, as paths.
type Result struct {
	Written, Removed []string
	// Kept are files that were left alone because they are not harnessly's or were edited since.
	Kept []string
}

// Changed says whether the run wrote or removed anything.
func (r Result) Changed() bool { return len(r.Written)+len(r.Removed) > 0 }

// Enabled reads RUNTIME_AGENT_SKILLS: anything but off, 0, false, no or none installs the skills.
func Enabled(getenv func(string) string) bool {
	switch strings.ToLower(strings.TrimSpace(getenv("RUNTIME_AGENT_SKILLS"))) {
	case "off", "0", "false", "no", "none":
		return false
	}
	return true
}

// ClaudePluginDir is the Claude Code plugin folder Provision fills.
func ClaudePluginDir(dataDir string) string { return filepath.Join(dataDir, "agent-skills", "claude") }

// ToolsDir is where the artifacts client lives.
func ToolsDir(dataDir string) string { return filepath.Join(dataDir, "agent-skills", "tools") }

//go:embed agents/browser-operator.md
var browserOperator string

// browserTools are the MCP tools of the browser-operator subagent, by their names without the server.
var browserTools = []string{"chrome_tabs", "chrome_open", "chrome_navigate", "chrome_snapshot", "chrome_click", "chrome_hover",
	"chrome_type", "chrome_select", "chrome_press_key", "chrome_wait_for", "chrome_screenshot", "chrome_close_tab"}

// browserOperatorFile is the subagent's definition with the tools named for the runtime's MCP server.
func (o Options) browserOperatorFile() file {
	server := o.MCPServer
	if server == "" {
		server = "harnessly"
	}
	names := make([]string, len(browserTools))
	for i, t := range browserTools {
		names[i] = "mcp__" + server + "__" + t
	}
	return file{data: []byte(strings.Replace(browserOperator, "__TOOLS__", strings.Join(names, ", "), 1)), mode: 0o644}
}

const manifestName = ".harnessly-managed.json"

type file struct {
	data []byte
	mode os.FileMode
}

type skill struct {
	name string
	// dir is the skill's folder in the source.
	dir string
	on  bool
}

func (o Options) skills() []skill {
	return []skill{
		{"harnessly", "upstream/agent-skills/plugins/harnessly/skills/harnessly", true},
		{"apps", "upstream/agent-skills/plugins/harnessly/skills/apps", true},
		{"widgets", "upstream/agent-skills/plugins/harnessly/skills/widgets", true},
		{"metis", "upstream/agent-skills/plugins/harnessly/skills/metis", true},
		{"boards", "upstream/agent-skills/plugins/boards/skills/boards", o.Boards},
		{"artifacts", "upstream/artifacts/skills/artifacts", o.Artifacts},
	}
}

// Provision writes the skills; the error joins what could not be written, the rest is done.
func Provision(o Options) (Result, error) {
	src := o.Source
	if src == nil {
		src = skills.Upstream
	}
	var res Result
	var errs []error

	version, err := sourceVersion(src)
	if err != nil {
		return res, err
	}

	claude := map[string]file{}
	codex := map[string]file{}
	for _, s := range o.skills() {
		if !s.on {
			continue
		}
		files, err := readTree(src, s.dir)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for rel, f := range files {
			// Keep the pinned upstream tree intact. Both agents get the runtime's board-opening order.
			if s.name == "harnessly" && rel == "SKILL.md" {
				const heading = "## Mockups and prototypes\n"
				const opening = "\nOpen the target before the first edit. After the kit choice, design new opens the new project; design page create opens a new page. For an edit, claim the existing board and keep it visible. If needed, use harnessly design panel <project> show --board <file> immediately. Leave the starter or last working version intact until a complete screen is ready. Sinopia handles onboarding and loading. Preserve hand edits and check the page on desktop and phone.\n"
				f.data = withDocuments(o.Documents, []byte(strings.Replace(string(f.data), heading, heading+opening, 1)))
			}
			if rel == "SKILL.md" && (s.name == "harnessly" || s.name == "metis") {
				f.data = withWorkflowPlanning(s.name, f.data)
			}
			claude[path.Join("skills", s.name, rel)] = f
			codex[path.Join(s.name, rel)] = f
		}
	}
	claude["agents/browser-operator.md"] = o.browserOperatorFile()
	claude[".claude-plugin/plugin.json"] = file{data: pluginJSON(version), mode: 0o644}

	sync := func(root, manifest string, want map[string]file) {
		r, err := syncTree(root, manifest, want)
		res.Written = append(res.Written, r.Written...)
		res.Removed = append(res.Removed, r.Removed...)
		res.Kept = append(res.Kept, r.Kept...)
		if err != nil {
			errs = append(errs, err)
		}
	}
	sync(ClaudePluginDir(o.DataDir), filepath.Join(ClaudePluginDir(o.DataDir), manifestName), claude)
	if o.CodexHome != "" {
		root := filepath.Join(o.CodexHome, "skills", "harnessly")
		sync(root, filepath.Join(root, manifestName), codex)
	}
	if o.AntigravityConfigDir != "" {
		root := filepath.Join(o.AntigravityConfigDir, "skills")
		sync(root, filepath.Join(o.DataDir, "agent-skills", "antigravity-managed.json"), codex)
	}

	// The command line tools of the skills.
	tools := map[string]file{}
	if o.Artifacts {
		for _, rel := range []string{"bin/artifacts.mjs", "src/cli.mjs"} {
			data, err := fs.ReadFile(src, "upstream/artifacts/"+rel)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			tools["artifacts/"+rel] = file{data: data, mode: 0o644}
		}
	}
	sync(ToolsDir(o.DataDir), filepath.Join(ToolsDir(o.DataDir), manifestName), tools)

	if o.BinDir != "" {
		bin := map[string]file{}
		if o.Artifacts {
			shim := fmt.Sprintf("#!/bin/sh\n# Installed by harnessly; the client of the artifacts catalog (needs Node.js).\nexec node %s \"$@\"\n",
				shellQuote(filepath.Join(ToolsDir(o.DataDir), "artifacts", "bin", "artifacts.mjs")))
			bin["artifacts"] = file{data: []byte(shim), mode: 0o755}
		}
		if o.Boards {
			data, err := fs.ReadFile(src, "upstream/agent-skills/plugins/boards/skills/boards/scripts/boards")
			if err != nil {
				errs = append(errs, err)
			} else {
				bin["boards"] = file{data: data, mode: 0o755}
			}
		}
		if o.Heavy && o.Harnessly != "" {
			for _, tool := range heavy.Tools {
				bin[tool] = file{data: []byte(heavyLauncher(o.Harnessly, o.BinDir, tool)), mode: 0o755}
			}
		}
		sync(o.BinDir, filepath.Join(o.DataDir, "agent-skills", "bin-managed.json"), bin)
		if o.Harnessly != "" {
			linkHarnessly(o.BinDir, o.Harnessly)
		}
	}
	return res, errors.Join(errs...)
}

// linkHarnessly makes <bin>/harnessly point at the executable when nothing is there yet.
func linkHarnessly(bin, target string) {
	link := filepath.Join(bin, "harnessly")
	if _, err := os.Lstat(link); err == nil {
		return
	}
	if _, err := os.Stat(target); err != nil {
		return
	}
	if os.MkdirAll(bin, 0o755) == nil {
		_ = os.Symlink(target, link)
	}
}

// heavyLauncher is <bin>/<tool>: the tool through `harnessly heavy`, or the real tool when harnessly is gone.
func heavyLauncher(harnessly, bin, tool string) string {
	return "#!/bin/sh\n" +
		"# Installed by harnessly (" + heavy.Marker + "): heavy checks share the machine's few slots. See `harnessly heavy --help`.\n" +
		"h=" + shellQuote(harnessly) + "\n" +
		"if [ -x \"$h\" ]; then exec \"$h\" heavy --skip " + shellQuote(bin) + " " + tool + " \"$@\"; fi\n" +
		"if [ -n \"$HARNESSLY_HEAVY_FALLBACK\" ]; then echo \"" + tool + ": not installed (only harnessly's launcher is on PATH)\" >&2; exit 127; fi\n" +
		"PATH=$(printf '%s' \"$PATH\" | tr ':' '\\n' | grep -vxF " + shellQuote(bin) + " | paste -sd: -)\n" +
		"HARNESSLY_HEAVY_FALLBACK=1\n" +
		"export PATH HARNESSLY_HEAVY_FALLBACK\n" +
		"exec " + tool + " \"$@\"\n"
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// sourceVersion identifies the vendored files: the start of the hash of their manifest.
func sourceVersion(src fs.FS) (string, error) {
	raw, err := fs.ReadFile(src, "MANIFEST.sha256")
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:12], nil
}

func pluginJSON(version string) []byte {
	b, _ := json.MarshalIndent(map[string]any{
		"name":        "harnessly",
		"version":     "0.0.0-" + version,
		"description": "Skills for agents running in a harnessly workspace: the harnessly command, boards and artifacts.",
		"homepage":    "https://github.com/ly-solutions/harnessly",
		"license":     "AGPL-3.0-only",
		"author":      map[string]string{"name": "Ly Solutions", "url": "https://github.com/ly-solutions"},
	}, "", "  ")
	return append(b, '\n')
}

// readTree reads every file under dir of src; relative paths in the result use "/".
func readTree(src fs.FS, dir string) (map[string]file, error) {
	out := map[string]file{}
	err := fs.WalkDir(src, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(src, p)
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(p, dir+"/")
		mode := os.FileMode(0o644)
		if strings.HasPrefix(rel, "scripts/") {
			mode = 0o755
		}
		out[rel] = file{data: data, mode: mode}
		return nil
	})
	return out, err
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// syncTree makes root hold want, as far as the manifest says the files are harnessly's.
func syncTree(root, manifestPath string, want map[string]file) (Result, error) {
	var res Result
	var errs []error
	old := map[string]string{}
	if raw, err := os.ReadFile(manifestPath); err == nil {
		var m struct {
			Files map[string]string `json:"files"`
		}
		if json.Unmarshal(raw, &m) == nil && m.Files != nil {
			old = m.Files
		}
	}
	kept := map[string]string{}

	rels := make([]string, 0, len(want))
	for rel := range want {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	for _, rel := range rels {
		f := want[rel]
		target := filepath.Join(root, filepath.FromSlash(rel))
		h := sum(f.data)
		cur, err := os.ReadFile(target)
		switch {
		case err == nil && sum(cur) == h:
			if st, err := os.Stat(target); err == nil && st.Mode().Perm() != f.mode {
				_ = os.Chmod(target, f.mode)
			}
		case err == nil && old[rel] != "" && sum(cur) == old[rel]:
			// Written by harnessly and not touched since: the new version replaces it.
			if err := writeFile(target, f); err != nil {
				errs = append(errs, err)
				kept[rel] = old[rel]
				continue
			}
			res.Written = append(res.Written, target)
		case err == nil:
			res.Kept = append(res.Kept, target)
			continue
		case errors.Is(err, fs.ErrNotExist):
			if err := writeFile(target, f); err != nil {
				errs = append(errs, err)
				continue
			}
			res.Written = append(res.Written, target)
		default:
			errs = append(errs, err)
			continue
		}
		kept[rel] = h
	}

	for rel, h := range old {
		if _, still := want[rel]; still {
			continue
		}
		target := filepath.Join(root, filepath.FromSlash(rel))
		cur, err := os.ReadFile(target)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err == nil && sum(cur) == h:
			if err := os.Remove(target); err != nil {
				errs = append(errs, err)
				kept[rel] = h
				continue
			}
			res.Removed = append(res.Removed, target)
			pruneEmpty(filepath.Dir(target), root)
		default:
			// Edited since: the person's now.
			res.Kept = append(res.Kept, target)
		}
	}

	if len(kept) == 0 && len(old) == 0 {
		return res, errors.Join(errs...)
	}
	if err := writeManifest(manifestPath, kept, old); err != nil {
		errs = append(errs, err)
	}
	return res, errors.Join(errs...)
}

func writeManifest(path string, files, old map[string]string) error {
	if len(files) == len(old) {
		same := true
		for k, v := range files {
			if old[k] != v {
				same = false
			}
		}
		if same {
			return nil
		}
	}
	raw, _ := json.MarshalIndent(map[string]any{"files": files}, "", "  ")
	return writeFile(path, file{data: append(raw, '\n'), mode: 0o644})
}

func pruneEmpty(dir, root string) {
	for dir != root && strings.HasPrefix(dir, root) {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

// writeFile writes through a temporary file, so an agent that reads a skill never sees half of it.
func writeFile(target string, f file) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".harnessly-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(f.data)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr, os.Chmod(name, f.mode)); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, target); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// Keep upstream byte-for-byte verifiable. Local planning guidance belongs
// to the same runtime version as the CLI, MCP schema and workspace prompt.
func withWorkflowPlanning(name string, data []byte) []byte {
	text := string(data)
	if name == "harnessly" {
		const header = "## Routines: what should happen again and again\n"
		return []byte(strings.Replace(text, header, header+"\n"+strings.TrimSpace(automationdef.Planning)+"\n", 1))
	}
	const from = "  counts as «what to look at», and it names every system the answer needs"
	const until = "\n- **An event to wait for**"
	prefix, rest, found := strings.Cut(text, from)
	_, suffix, complete := strings.Cut(rest, until)
	if !found || !complete {
		return data
	}
	return []byte(prefix + "  counts as «what to look at». Name the verified sources in every brief.\n  " + strings.TrimSpace(automationdef.Planning) + until + suffix)
}
