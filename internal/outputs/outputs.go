// Package outputs tells what a tool call made that the person opens (wire.TurnOutput): a page the Artifact tool or
// the artifacts CLI published, a design of the library the agent wrote into, a document of the repository, a merge
// request a command opened, a stand. A plain file is not one. The feed reads it per turn, the sources index per chat.
package outputs

import (
	"github.com/ly-solutions/harnessly/internal/gitpush"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"

	"github.com/ly-solutions/harnessly/internal/delivery"
	"github.com/ly-solutions/harnessly/internal/docsreader"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// Config names the hosts that tell a page of the catalogue and a stand.
type Config struct {
	// DocsHost serves the team's published pages (RUNTIME_DOCS_HOST); StandDomain the feature stands (RUNTIME_STAND_DOMAIN).
	DocsHost, StandDomain string
	// ReaderHost and ReaderPath are where the platform reads a document (https://<ReaderHost><ReaderPath><slug>,
	// RUNTIME_PLATFORM_HOST and RUNTIME_DOCS_READER_PATH): a document too, never a stand. "" for none.
	ReaderHost, ReaderPath string
	// HubReader is where the machine's hub shows its documents (internal/docsreader): a document too.
	HubReader docsreader.Reader
	// CLI is the name the deployment gives the harnessly command (RUNTIME_CLI_NAME): `<CLI> open <link>` is read as
	// `harnessly open <link>` is.
	CLI string
	// TrackerURL is the tracker's origin (RUNTIME_TRACKER_URL, or the organization's, hub_links.go): its tasks are
	// <TrackerURL>/issue/<KEY>, and `open <KEY>` shows one.
	TrackerURL string
	// TaskKey is a task's key (RUNTIME_TASK_KEY_RE); nil for the tracker's usual PROJECT-123.
	TaskKey *regexp.Regexp
}

// FromEnv is the Config the environment names.
func FromEnv() Config {
	cfg := Config{
		DocsHost:    strings.TrimSpace(os.Getenv("RUNTIME_DOCS_HOST")),
		StandDomain: strings.TrimSpace(os.Getenv("RUNTIME_STAND_DOMAIN")),
		ReaderHost:  strings.TrimSpace(os.Getenv("RUNTIME_PLATFORM_HOST")),
		ReaderPath:  strings.TrimSpace(os.Getenv("RUNTIME_DOCS_READER_PATH")),
		HubReader:   docsreader.FromEnv(os.Getenv),
		CLI:         strings.TrimSpace(os.Getenv("RUNTIME_CLI_NAME")),
		TrackerURL:  strings.TrimRight(strings.TrimSpace(os.Getenv("RUNTIME_TRACKER_URL")), "/"),
	}
	if cfg.TrackerURL == "" {
		// The organization's tracker (cmd/runtime/hub_links.go): only where a task's key leads.
		cfg.TrackerURL = strings.TrimRight(strings.TrimSpace(os.Getenv("RUNTIME_LINK_TRACKER_URL")), "/")
	}
	if re := strings.TrimSpace(os.Getenv("RUNTIME_TASK_KEY_RE")); re != "" {
		if compiled, err := regexp.Compile(re); err == nil {
			cfg.TaskKey = compiled
		}
	}
	if cfg.ReaderHost != "" && cfg.ReaderPath == "" {
		cfg.ReaderPath = "/agents/docs/"
	}
	return cfg
}

// Call is what a tool call says of itself that its result completes: the command it ran, what an Artifact call
// publishes, and whether it is the MCP tool that hands a file over.
type Call struct {
	Tool    string
	Command string
	Publish *jsvalue.Object
	Deliver bool
}

// TitleMax is the longest title a card gets, in runes.
const TitleMax = 120

var (
	// A merge request on GitLab, a pull request on GitHub.
	mrLinkRe = regexp.MustCompile(`^https?://[^/]+/.+?/(?:-/)?(?:merge_requests|pull)/\d+$`)
	// A claude.ai artifact; a page of the team's catalogue is told by its host (artifactLink).
	claudeArtifactRe = regexp.MustCompile(`^https?://claude\.ai/(?:code/)?artifact/`)
	// The artifacts CLI publishing a page: `<name>-artifact publish …`, `harnessly artifact publish …`, `harnessly docs publish …` (through the hub).
	artifactCmdRe = regexp.MustCompile(`(?:^|[;&|\n])\s*(?:[\w./-]+-)?artifacts?\s+publish\b|(?:^|[;&|\n])\s*harnessly\s+(?:docs?|artifacts?)\s+publish\b`)
	boardCmdRe    = regexp.MustCompile(`(?:^|[;&|\n])\s*(?:[\w./-]+-)?board\s+(create|edit)\b`)
	slugFlagRe    = regexp.MustCompile(`(?:^|\s)--slug[=\s]+['"]?([\w-]+)(?:['"\s;&|]|$)`)
	boardUpdateRe = regexp.MustCompile(`\bboard\s+edit\s+['"]?([^\s'";&|]+)`)
	// The name of one feature stand under the stands' domain.
	standNameRe = regexp.MustCompile(`^[\w-]+$`)
	// A dev server the agent shows: `harnessly open http://localhost:5173` (or the deployment's name of the command).
	openCmdRe = regexp.MustCompile(`(?:^|[\s;&|(/])([\w-]+)\s+open\s+['"]?(https?://[^\s'";&|)]+)`)
	// A task the agent shows by its key: `harnessly open HRN-1426`.
	openKeyRe = regexp.MustCompile(`(?:^|[\s;&|(/])([\w-]+)\s+open\s+['"]?([A-Z][A-Z0-9]{1,15}-\d{1,7})(?:['"\s;&|)]|$)`)
	// A task of the tracker by its address: /issue/<KEY>.
	issuePathRe = regexp.MustCompile(`^/issue/([A-Z][A-Z0-9]{1,15}-\d{1,7})(?:/.*)?$`)
	// A commit on GitLab (…/-/commit/<sha>) or GitHub (…/commit/<sha>).
	gitPushRe    = regexp.MustCompile(`(?:^|[\s;&|(])git\s+(?:-\S+\s+\S+\s+)*push\b`)
	commitLinkRe = regexp.MustCompile(`^https?://[^/]+/(.+?)/(?:-/)?commit/([0-9a-f]{7,40})/?$`)
	// The slug of a document in the reader's path.
	readerSlugRe = regexp.MustCompile(`^[\w-]+/?$`)
	// A file handed to the person: `harnessly deliver <path>`.
	deliverCmdRe = regexp.MustCompile(`(?:^|[\s;&|(])(?:harnessly)\s+deliver\b`)
	// --title "…", --title='…', -t "…".
	titleFlagRe = regexp.MustCompile(`(?:--title|\s-t)[=\s]+(?:"([^"]+)"|'([^']+)'|(\S+))`)
	// The folder of a design of the library: …/design-artifacts/<id>/….
	designPathRe = regexp.MustCompile(`/design-artifacts/([a-z0-9][a-z0-9-]{0,62})/`)
	// designBoardRe is a board of a design: a .dc.html file right in its project folder.
	designBoardRe = regexp.MustCompile(`/design-artifacts/[a-z0-9][a-z0-9-]{0,62}/project/([^/]+\.dc\.html)$`)
)

// BoardWriter recognizes the board plugin tools whose successful replies describe a mutation.
func BoardWriter(tool string) (wire.OutputOp, bool) {
	switch {
	case tool == "board_create" || strings.HasSuffix(tool, "__board_create"):
		return wire.OutputCreated, true
	case tool == "board_edit" || strings.HasSuffix(tool, "__board_edit"):
		return wire.OutputChanged, true
	}
	return "", false
}

// IsDeliverTool: the MCP tool deliver_file, under whatever name its server is given.
func IsDeliverTool(tool string) bool {
	return tool == "deliver_file" || strings.HasSuffix(tool, "__deliver_file")
}

var linkRe = regexp.MustCompile("https?://[^\\s\"'<>()\\[\\]{}`]+")

func LinksIn(text string) []string {
	out := gitpush.CommitLinks(text)
	if out == nil {
		out = []string{}
	}
	for _, l := range linkRe.FindAllString(text, 16) {
		out = append(out, strings.TrimRight(l, ".,;:!?*"))
	}
	return out
}

// Of is what one call made, by its kind.
func Of(cfg Config, c Call, links []string) []wire.TurnOutput {
	if c.Publish != nil {
		return artifactOf(cfg, c.Publish, links)
	}
	if op, ok := BoardWriter(c.Tool); ok {
		if link := mutationLink(cfg, links, "", true); link != "" {
			return []wire.TurnOutput{{Kind: wire.OutputArtifact, Op: op, Ref: link, Title: SlugOf(link)}}
		}
		return nil
	}
	cmd := c.Command
	var out []wire.TurnOutput
	if c.Deliver || deliverCmdRe.MatchString(cmd) {
		// Only the record the tool wrote counts: a file the call merely names is not one the person was given.
		for _, info := range delivery.LinksIn(links) {
			title := info.Title
			if title == "" {
				title = info.Name
			}
			out = append(out, wire.TurnOutput{Kind: wire.OutputDelivery, Op: wire.OutputCreated, Ref: info.Path, Title: title,
				Name: info.Name, Mime: info.Mime, Size: info.Size, SHA256: info.SHA256})
		}
		if c.Deliver {
			return out
		}
		// One command may also open a page or push (`harnessly open …; … && harnessly deliver notes.md`): read on.
	}
	switch {
	case artifactCmdRe.MatchString(cmd):
		slug := ""
		op := wire.OutputCreated
		if m := slugFlagRe.FindStringSubmatch(cmd); m != nil {
			slug = m[1]
		}
		if strings.Contains(cmd, "--slug") {
			op = wire.OutputChanged
		}
		if link := mutationLink(cfg, links, slug, false); link != "" {
			return append(out, wire.TurnOutput{Kind: wire.OutputArtifact, Op: op, Ref: link, Title: titleOr(cmd, SlugOf(link))})
		}
	case boardCmdRe.MatchString(cmd):
		slug := ""
		op := wire.OutputCreated
		if m := boardUpdateRe.FindStringSubmatch(cmd); m != nil {
			op = wire.OutputChanged
			slug = SlugOf(m[1])
		}
		if link := mutationLink(cfg, links, slug, true); link != "" {
			return append(out, wire.TurnOutput{Kind: wire.OutputArtifact, Op: op, Ref: link, Title: titleOr(cmd, SlugOf(link))})
		}
	case strings.Contains(cmd, "glab mr create") || strings.Contains(cmd, "gh pr create") ||
		(strings.Contains(cmd, "git push") && strings.Contains(cmd, "merge_request.create")):
		if link := first(links, mrLinkRe.MatchString); link != "" {
			return append(out, wire.TurnOutput{Kind: wire.OutputMR, Op: wire.OutputCreated, Ref: link, Title: titleOr(cmd, mrName(link))})
		}
	}
	// A push names the commits it put on the server (gitpush, in the result's links): each is a commit of the chat.
	if gitPushRe.MatchString(cmd) {
		for _, link := range links {
			if m := commitLinkRe.FindStringSubmatch(link); m != nil {
				out = append(out, wire.TurnOutput{Kind: wire.OutputCommit, Op: wire.OutputCreated, Ref: link, Title: path.Base(m[1]) + " " + m[2][:min(len(m[2]), 9)]})
			}
		}
	}
	ours := func(name string) bool { return name == "harnessly" || (cfg.CLI != "" && name == cfg.CLI) }
	if m := openCmdRe.FindStringSubmatch(cmd); m != nil && ours(m[1]) {
		if o, ok := opened(cfg, m[2]); ok {
			out = append(out, o)
		}
	} else if m := openKeyRe.FindStringSubmatch(cmd); m != nil && ours(m[1]) && cfg.TrackerURL != "" && cfg.taskKey(m[2]) {
		out = append(out, wire.TurnOutput{Kind: wire.OutputTask, Op: wire.OutputCreated, Ref: cfg.TrackerURL + "/issue/" + m[2], Title: m[2]})
	}
	return out
}

// A command can print URLs it read as well as what it published. Match an explicit target, or require
// an unambiguous output. Several URLs for the same page (reader, public link) still name one result.
func mutationLink(cfg Config, links []string, slug string, board bool) string {
	var result string
	for _, link := range links {
		if !ArtifactLink(cfg, link) {
			continue
		}
		u, err := url.Parse(link)
		if err != nil || strings.HasPrefix(u.Path, "/b/") != board {
			continue
		}
		if strings.EqualFold(u.Host, cfg.DocsHost) && !board && !strings.HasPrefix(u.Path, "/a/") && cfg.HubReader.Slug(link) == "" {
			continue
		}
		key := SlugOf(link)
		if key == "" || key == "api" || (slug != "" && key != slug) {
			continue
		}
		if result != "" && SlugOf(result) != key {
			return ""
		}
		if result == "" {
			result = link
		}
	}
	return result
}

// artifactOf is the page an Artifact call published: the address in its result, its title or its file's name.
func artifactOf(cfg Config, pub *jsvalue.Object, links []string) []wire.TurnOutput {
	link := first(links, func(l string) bool { return ArtifactLink(cfg, l) })
	op := wire.OutputCreated
	if updated := pub.String("url"); updated != "" {
		op = wire.OutputChanged
		if link == "" {
			link = updated
		}
	}
	if link == "" {
		return nil
	}
	title := pub.String("title")
	if title == "" {
		if f := pub.String("file"); f != "" {
			title = strings.TrimSuffix(path.Base(f), path.Ext(f))
		}
	}
	if title == "" {
		title = SlugOf(link)
	}
	return []wire.TurnOutput{{Kind: wire.OutputArtifact, Op: op, Ref: link, Title: Clip(title)}}
}

// opened is what `harnessly open <link>` showed: a page of the catalogue (a document of the reader among them), a
// merge request, a stand or a dev server of the machine. Any other site makes no card: it is no stand (a
// document opened through the reader was a «stand» card).
func opened(cfg Config, link string) (wire.TurnOutput, bool) {
	switch {
	case ArtifactLink(cfg, link):
		return wire.TurnOutput{Kind: wire.OutputArtifact, Ref: link, Title: SlugOf(link)}, true
	case mrLinkRe.MatchString(link):
		return wire.TurnOutput{Kind: wire.OutputMR, Op: wire.OutputCreated, Ref: link, Title: mrName(link)}, true
	case commitLinkRe.MatchString(link):
		m := commitLinkRe.FindStringSubmatch(link)
		return wire.TurnOutput{Kind: wire.OutputCommit, Op: wire.OutputCreated, Ref: link, Title: path.Base(m[1]) + " " + m[2][:min(len(m[2]), 9)]}, true
	case cfg.taskLink(link) != "":
		key := cfg.taskLink(link)
		return wire.TurnOutput{Kind: wire.OutputTask, Op: wire.OutputCreated, Ref: link, Title: key}, true
	case StandLink(cfg, link) || localLink(link):
		return wire.TurnOutput{Kind: wire.OutputStand, Op: wire.OutputCreated, Ref: link, Title: hostOf(link)}, true
	}
	return wire.TurnOutput{}, false
}

// taskKey says whether key is a task's key as the deployment writes them.
func (cfg Config) taskKey(key string) bool {
	return cfg.TaskKey == nil || cfg.TaskKey.MatchString(key)
}

// taskLink is the key of a task of the tracker the link is (<TrackerURL>/issue/<KEY>), "" for any other link.
func (cfg Config) taskLink(link string) string {
	if cfg.TrackerURL == "" {
		return ""
	}
	u, err := url.Parse(link)
	t, terr := url.Parse(cfg.TrackerURL)
	if err != nil || terr != nil || !strings.EqualFold(u.Host, t.Host) {
		return ""
	}
	m := issuePathRe.FindStringSubmatch(u.Path)
	if m == nil || !cfg.taskKey(m[1]) {
		return ""
	}
	return m[1]
}

// localLink is a server of this machine: http(s)://localhost:<port>, 127.0.0.1, 0.0.0.0, [::1].
func localLink(link string) bool {
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Port() == "" {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "0.0.0.0", "::1":
		return true
	}
	return false
}

// Wrote is what a write or an edit of a file made: a design of the library, a document of the repository; nothing
// for any other file.
func Wrote(p string, created bool) (wire.TurnOutput, bool) {
	op := wire.OutputChanged
	if created {
		op = wire.OutputCreated
	}
	if m := designPathRe.FindStringSubmatch(p); m != nil {
		// A page written into a design changes it: the design is made by the library, not by a write.
		out := wire.TurnOutput{Kind: wire.OutputDesign, Op: wire.OutputChanged, Ref: m[1], Title: m[1]}
		if b := designBoardRe.FindStringSubmatch(p); b != nil {
			out.Pages = []string{b[1]}
		}
		return out, true
	}
	if isDoc(p) {
		return wire.TurnOutput{Kind: wire.OutputDoc, Op: op, Ref: p, Title: strings.TrimSuffix(path.Base(p), path.Ext(p))}, true
	}
	return wire.TurnOutput{}, false
}

// isDoc: a Markdown file in a folder of documents (docs/, .knowledge/), not one of the agent's own notes.
func isDoc(p string) bool {
	if !strings.EqualFold(path.Ext(p), ".md") {
		return false
	}
	return strings.Contains(p, "/docs/") || strings.Contains(p, "/.knowledge/") || strings.HasPrefix(p, "docs/")
}

func first(links []string, is func(string) bool) string {
	for _, l := range links {
		if is(l) {
			return l
		}
	}
	return ""
}

// ArtifactLink tells a claude.ai artifact or a page of the team's catalogue, the host RUNTIME_DOCS_HOST names.
func ArtifactLink(cfg Config, link string) bool {
	if claudeArtifactRe.MatchString(link) {
		return true
	}
	if cfg.HubReader.Slug(link) != "" {
		return true
	}
	host := cfg.DocsHost
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	if host != "" && strings.EqualFold(u.Host, host) {
		return true
	}
	// The platform's reader of a document: https://<ReaderHost><ReaderPath><slug>, nothing else of the platform.
	if cfg.ReaderHost == "" || cfg.ReaderPath == "" || !strings.EqualFold(u.Host, cfg.ReaderHost) {
		return false
	}
	rest, ok := strings.CutPrefix(u.Path, cfg.ReaderPath)
	return ok && readerSlugRe.MatchString(rest)
}

// StandLink tells a feature stand, a preview of a branch: one name under RUNTIME_STAND_DOMAIN (`.preview.example.com`).
func StandLink(cfg Config, link string) bool {
	domain := strings.TrimPrefix(cfg.StandDomain, ".")
	u, err := url.Parse(link)
	if domain == "" || err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	name, ok := strings.CutSuffix(strings.ToLower(u.Hostname()), "."+strings.ToLower(domain))
	return ok && standNameRe.MatchString(name)
}

// titleOr is the --title the command gives, else the fallback.
func titleOr(cmd, fallback string) string {
	if m := titleFlagRe.FindStringSubmatch(cmd); m != nil {
		for _, g := range m[1:] {
			if g != "" {
				return g
			}
		}
	}
	return fallback
}

// mrName is a merge request as its chip calls it: «harnessly !80», «repo #12».
func mrName(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return link
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 3 {
		return link
	}
	n, kind := parts[len(parts)-1], parts[len(parts)-2]
	project := ""
	for _, p := range parts[:len(parts)-2] {
		if p != "-" {
			project = p
		}
	}
	mark := "!"
	if kind == "pull" {
		mark = "#"
	}
	return project + " " + mark + n
}

func hostOf(link string) string {
	if u, err := url.Parse(link); err == nil && u.Host != "" {
		return u.Host
	}
	return link
}

// SlugOf is the last part of a page's address, its name when nothing else names it.
func SlugOf(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return link
	}
	if p := strings.Trim(u.Path, "/"); p != "" {
		return path.Base(p)
	}
	return hostOf(link)
}

func Clip(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > TitleMax {
		return string(r[:TitleMax-1]) + "…"
	}
	return s
}
