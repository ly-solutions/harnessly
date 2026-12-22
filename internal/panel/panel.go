// Package panel is what an agent may ask of the right pane of its own tab and what the pane answers: the command
// parser, the cleaning of a page's answer, and the bridge that carries a command to the person's page over the sync
// socket and the answer back to the agent that waits for it.
package panel

import (
	"context"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/docsreader"
	"github.com/ly-solutions/harnessly/internal/jscompat"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/tmux"
)

const (
	MaxArg     = 512
	MaxMessage = 400

	// NativeBrowserTab is an intent destination available only to the Mac shell.
	NativeBrowserTab = "native-browser"
)

// IsTabKind says whether v names a kind of the registry.
func IsTabKind(v any) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	for _, k := range registry {
		if k.name == s {
			return true
		}
	}
	return false
}

// Targets are the deployment's addresses a command may point a tab at.
type Targets struct {
	// StandDomain is the domain of the feature stands (".preview.example.org"); "" opens none.
	StandDomain string
	// PortalHost publishes documents (/a/<slug>) and boards (/b/<slug>); ReaderHost is the platform, whose reader
	// shows a document at ReaderPath<slug>.
	PortalHost, ReaderHost string
	// ArtifactsHost and BoardsHost are the hosts of a deployment that serves documents (/a/<slug>) and boards (/b/<slug>)
	// from separate servers; PortalHost is the one host that serves both.
	ArtifactsHost, BoardsHost string
	ReaderPath                string
	// HubReader is where the machine's hub shows its documents (internal/docsreader), asked each time: the hub may name it
	// while the runtime runs. nil, or the zero Reader: no hub, or one that keeps no documents.
	HubReader func() docsreader.Reader
	// GitLabHosts are the GitLab servers whose merge requests and commits a tab shows; the first is named in hints.
	GitLabHosts []string
	// GitHubHost is the GitHub whose pull requests, commits and issues the same tab shows ("" is github.com).
	GitHubHost string
	// TaskKey matches a key of the tracker; TaskExamples are named in the hint.
	TaskKey      *regexp.Regexp
	TaskExamples string
	// TrackerHosts are the tracker's servers: the page of a task there opens the task tab, as its key does.
	TrackerHosts []string
	// DesignRef is the id of the machine's design that a text names (its id, its folder or a file in it, its title),
	// "" for none; nil: the machine has no design library and "open design" takes no target.
	DesignRef func(text string) string
	// DesignBoard is the design of the machine's library an absolute path lies in and the board of it the path is (a
	// page under the design's project/, as its viewer names it; "" for the design's other files), ("", "") outside the
	// library; nil: no library. A file of a design opens in the design's tab, never as a file.
	DesignBoard func(path string) (design, board string)
	// AppRef is the canonical "<app id>[/<view>]" of an installed app's pane view that a text names, "" for none; nil:
	// the machine has no apps and "open app" takes no target.
	AppRef func(text string) string
	// AppWhyNot says why an installed app the text names opens no pane view when it is the app's state (it waits for
	// the person's consent, it is turned off), "" otherwise; nil says nothing more than the hint.
	AppWhyNot func(text string) string
	// Resolve asks what the deployment's connections (an issue tracker, a wiki) and its documents provider make of an
	// address, before any generic site: a zero Link is "none of mine". nil: nothing is asked.
	Resolve func(ctx context.Context, text string) Link
	// NativeBrowser permits an external URL intent from the owning chat's CLI.
	NativeBrowser bool
}

// Link is where one address opens. Tab "link" is an address that opens in no tab of the pane: Reason says why
// (ReasonConnect: the connection that reads it has no working sign-in; ReasonEmbed: its service cannot be framed) and
// Target is the address itself, which the person may open by choice, never in the remote browser by itself.
type Link struct {
	Tab, Target, Reason string
	Choices             []LinkChoice // Exact native task targets, only when Reason is ReasonAccount.
}

type LinkChoice struct {
	Target, Label, Detail string
}

// The reasons a Link opens in no tab.
const (
	ReasonConnect = "connect"
	ReasonEmbed   = "embed"
	ReasonAccount = "account"
)

// ConnTarget is the target of the task tab for an issue ("issue") or a page ("page") of a connection: the connection's
// id and the key exactly as the provider writes it, never derived from an address.
func ConnTarget(conn, kind, key string) string { return "conn:" + conn + ":" + kind + ":" + key }

// ParseConnTarget is ConnTarget's inverse; ok is false for a target that names no connection.
func ParseConnTarget(target string) (conn, kind, key string, ok bool) {
	rest, ok := strings.CutPrefix(target, "conn:")
	if !ok {
		return "", "", "", false
	}
	parts := strings.SplitN(rest, ":", 3)
	if len(parts) != 3 || parts[0] == "" || parts[2] == "" || (parts[1] != "issue" && parts[1] != "page") {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

// DocTarget is the target of the artifacts tab for a document or a board of the provider, by its local name.
func (t Targets) DocTarget(slug string) string { return t.readerPath() + slug }

func (t Targets) hubReader() docsreader.Reader {
	if t.HubReader == nil {
		return docsreader.Reader{}
	}
	return t.HubReader()
}

func (t Targets) resolved(ctx context.Context, text string) Link {
	if t.Resolve == nil || !clean(text) {
		return Link{}
	}
	return t.Resolve(ctx, jsvalue.TrimJS(text))
}

func (t Targets) readerPath() string {
	if t.ReaderPath == "" {
		return "/agents/docs/"
	}
	return t.ReaderPath
}

// Command is a command the pane knows.
// maxPlace bounds a place in a file: it names a range, a time or a page, nothing long.
const maxPlace = 200

type Command struct {
	Kind   string // open, show, hide, status
	Tab    string
	Target string // "" for none
	// Auto: the runtime asked, seeing what the agent works on, not the agent; the person may switch these off.
	Auto bool
	// Reload: the thing changed, a tab that shows it reloads; nothing opens for it.
	Reload bool
	// Place: where in the file to show (a range of cells, a time, a page); "" for none.
	Place string
}

// JSON is the command as the sync socket carries it.
func (c Command) JSON() *jsvalue.Object {
	o := jsvalue.NewObject("kind", c.Kind)
	if c.Kind == "open" {
		o.Set("tab", c.Tab)
		if c.Target != "" {
			o.Set("target", c.Target)
		}
		if c.Auto {
			o.Set("auto", true)
		}
		if c.Reload {
			o.Set("reload", true)
		}
		if c.Place != "" {
			o.Set("place", c.Place)
		}
	}
	return o
}

type targetKind int

const (
	none targetKind = iota
	port
	path
	doc
	gitlab
	task
	designRef
	appRef
)

func clean(s string) bool { return tmux.StripControlChars(s) == s }

var portInput = regexp.MustCompile(`(?i)^(?:(?:https?://)?(?:localhost|127\.0\.0\.1|0\.0\.0\.0)?:)?(\d{1,5})(/.*)?$`)

func (t Targets) standURL(text string) string {
	if t.StandDomain == "" {
		return ""
	}
	u, err := url.Parse(jsvalue.TrimJS(text))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Port() != "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if !t.isStandHost(host) {
		return ""
	}
	p := u.EscapedPath()
	if p == "" {
		p = "/"
	}
	if u.RawQuery != "" {
		p += "?" + u.RawQuery
	}
	if p == "/" {
		p = ""
	}
	return "https://" + host + p
}

var standLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// isStandHost: one label under the stand domain; the panel's own slots (ai-…) and the sign-in host (auth) are not stands.
func (t Targets) isStandHost(host string) bool {
	if !strings.HasSuffix(host, t.StandDomain) {
		return false
	}
	label := strings.TrimSuffix(host, t.StandDomain)
	return standLabel.MatchString(label) && !strings.HasPrefix(label, "ai-") && label != "auth"
}

func (t Targets) portTarget(text string) string {
	if !clean(text) {
		return ""
	}
	if s := t.standURL(text); s != "" {
		return s
	}
	m := portInput.FindStringSubmatch(jsvalue.TrimJS(text))
	if m == nil {
		return ""
	}
	n, _ := strconv.Atoi(m[1])
	if n < 1 || n > 65535 {
		return ""
	}
	p := m[2]
	if p == "" {
		p = "/"
	}
	decoded, ok := decodeURI(p)
	if !ok {
		return ""
	}
	p = encodeURI(decoded)
	if p == "/" {
		p = ""
	}
	return "localhost:" + strconv.Itoa(n) + p
}

func pathTarget(text string) string {
	c := jsvalue.TrimJS(text)
	if c == "" || !clean(c) {
		return ""
	}
	for _, part := range strings.Split(c, "/") {
		if part == ".." {
			return ""
		}
	}
	return c
}

func nativeBrowserTarget(text string) string {
	address, err := url.Parse(urlTarget(text))
	if err != nil || address.Hostname() == "" || address.User != nil ||
		(address.Scheme != "http" && address.Scheme != "https") {
		return ""
	}
	return address.String()
}

func urlTarget(text string) string {
	c := jsvalue.TrimJS(text)
	if c == "" || !clean(c) {
		return ""
	}
	return c
}

var (
	slugRe     = regexp.MustCompile(`^[\w-]+$`)
	boardKeyRe = regexp.MustCompile(`^[\w-]{1,64}$`)
	portalPath = regexp.MustCompile(`^/(a|b)/([\w-]+)/?$`)
)

// portalURL is a link to a portal server: https, or plain http for a server on this machine (a local install).
func portalURL(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return nil
	}
	switch u.Scheme {
	case "https":
		return u
	case "http":
		switch strings.ToLower(u.Hostname()) {
		case "localhost", "127.0.0.1", "::1":
			return u
		}
	}
	return nil
}

func httpsURL(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil
	}
	return u
}

// serves says whether the address is on a server of the portal that serves documents (kind "a") or boards (kind "b").
func (t Targets) serves(u *url.URL, kind string) bool {
	if t.PortalHost != "" && strings.ToLower(u.Hostname()) == t.PortalHost {
		return true
	}
	host := strings.ToLower(u.Host)
	return (kind == "a" && t.ArtifactsHost != "" && host == t.ArtifactsHost) ||
		(kind == "b" && t.BoardsHost != "" && host == t.BoardsHost)
}

func (t Targets) docSlug(raw string) string {
	u := portalURL(raw)
	if u == nil {
		return ""
	}
	if m := portalPath.FindStringSubmatch(u.Path); m != nil && !(m[1] == "b" && m[2] == "api") && t.serves(u, m[1]) {
		return m[2]
	}
	if host := strings.ToLower(u.Hostname()); t.ReaderHost != "" && host == t.ReaderHost {
		rest, ok := strings.CutPrefix(u.Path, t.readerPath())
		rest = strings.TrimSuffix(rest, "/")
		if ok && slugRe.MatchString(rest) {
			return rest
		}
	}
	return ""
}

func (t Targets) boardFrameURL(raw string) string {
	u := portalURL(raw)
	if u == nil {
		return ""
	}
	m := portalPath.FindStringSubmatch(u.Path)
	if m == nil || m[1] != "b" || m[2] == "api" || !t.serves(u, "b") {
		return ""
	}
	q := u.Query()
	key := q.Get("k")
	if !boardKeyRe.MatchString(key) {
		return ""
	}
	out := u.Scheme + "://" + strings.ToLower(u.Host) + "/b/" + m[2] + "?k=" + key
	if at := q.Get("at"); at != "" && boardKeyRe.MatchString(at) {
		out += "&at=" + at
	}
	return out
}

func (t Targets) isPaneDocTarget(s string) bool {
	rest, ok := strings.CutPrefix(s, t.readerPath())
	if hub := t.hubReader(); !ok && hub.Set() {
		rest, ok = strings.CutPrefix(s, hub.Path())
	}
	return (ok && slugRe.MatchString(rest)) || (t.boardFrameURL(s) != "" && t.boardFrameURL(s) == s)
}

func (t Targets) docTarget(text string) string {
	u := urlTarget(text)
	if u == "" {
		return ""
	}
	if t.isPaneDocTarget(u) {
		return u
	}
	if b := t.boardFrameURL(u); b != "" {
		return b
	}
	// A document of the hub is read at the hub's own path, by whichever of its addresses it was named: one target, one tab.
	// The machine's own path (/m/<id>/docs/) is another page.
	hub := t.hubReader()
	if slug := hub.Slug(u); slug != "" {
		return hub.Path() + slug
	}
	if slug := t.docSlug(u); slug != "" {
		if hub.Told() && isDocAddress(u) {
			return hub.Path() + slug
		}
		return t.readerPath() + slug
	}
	return ""
}

// isDocAddress tells a document's address on the portal, /a/<slug>, from a board's.
func isDocAddress(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	m := portalPath.FindStringSubmatch(u.Path)
	return m != nil && m[1] == "a"
}

var (
	mrPath     = regexp.MustCompile(`^/(.+?)/-/merge_requests/(\d+)`)
	commitPath = regexp.MustCompile(`^/(.+?)/-/commit/([0-9a-f]{7,40})(?:/|$)`)

	// GitHub: /owner/repo/pull/12 (and its /files, /commits/…), /owner/repo/commit/<sha>, /owner/repo/issues/12.
	githubName       = `[A-Za-z0-9._-]{1,100}`
	githubPullPath   = regexp.MustCompile(`^/` + githubName + `/` + githubName + `/pull/[1-9][0-9]{0,8}(?:/.*)?$`)
	githubIssuePath  = regexp.MustCompile(`^/` + githubName + `/` + githubName + `/issues/[1-9][0-9]{0,8}/?$`)
	githubCommitPath = regexp.MustCompile(`^/` + githubName + `/` + githubName + `/commits?/[0-9a-fA-F]{7,40}/?$`)
)

func (t Targets) githubHost() string {
	if t.GitHubHost != "" {
		return strings.ToLower(t.GitHubHost)
	}
	return "github.com"
}

// changeTarget is a link to a merge request or a commit of a GitLab of the deployment, or to a pull request, a commit
// or an issue of its GitHub: all of them open in the one tab that shows a change through the service's API, as the
// services refuse frames.
func (t Targets) changeTarget(text string) string {
	raw := urlTarget(text)
	u := httpsURL(raw)
	if u == nil || u.User != nil || u.Port() != "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == t.githubHost() {
		if githubPullPath.MatchString(u.Path) || githubIssuePath.MatchString(u.Path) || githubCommitPath.MatchString(u.Path) {
			return raw
		}
		return ""
	}
	known := false
	for _, h := range t.GitLabHosts {
		known = known || h == host
	}
	if !known || (!mrPath.MatchString(u.Path) && !commitPath.MatchString(u.Path)) {
		return ""
	}
	return raw
}

func (t Targets) taskTarget(text string) string {
	key := jsvalue.TrimJS(text)
	if t.TaskKey != nil && t.TaskKey.MatchString(key) {
		return key
	}
	return ""
}

var issuePath = regexp.MustCompile(`^/(?:youtrack/)?issue/([A-Za-z][A-Za-z0-9]*-\d+)(?:/|$)`)

// trackerTask is the key of a task's page on the tracker (https://<tracker>/issue/<key>), "" for any other address.
func (t Targets) trackerTask(text string) string {
	u := httpsURL(urlTarget(text))
	if u == nil || u.User != nil {
		return ""
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	known := false
	for _, h := range t.TrackerHosts {
		known = known || h == host
	}
	m := issuePath.FindStringSubmatch(u.Path)
	if !known || m == nil {
		return ""
	}
	return t.taskTarget(m[1])
}

func nonEmpty(v ...string) []string {
	var out []string
	for _, s := range v {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (t Targets) hint(tab string, k targetKind) string {
	switch k {
	case port:
		return locale.Pick("open browser: opens a port of this machine (4400, localhost:4400/path) or a feature stand https://<slug>"+t.StandDomain+"; the agent does not open other external addresses",
			"open browser: открывается порт этой машины (4400, localhost:4400/путь) или фича-стенд https://<slug>"+t.StandDomain+"; другие внешние адреса агент не открывает")
	case doc:
		if hub := t.hubReader(); hub.Set() || (t.PortalHost == "" && t.ArtifactsHost == "" && t.BoardsHost == "") {
			return t.docHint(hub)
		}
		if t.PortalHost == "" {
			where := strings.Join(nonEmpty(t.ArtifactsHost, t.BoardsHost), " or ")
			return locale.Pick("open artifacts: a link to a document or a board of "+where+" is required (…/a/<slug> or …/b/<slug>?k=<key>)",
				"open artifacts: нужна ссылка на документ или доску "+where+" (…/a/<slug> или …/b/<slug>?k=<ключ>)")
		}
		return locale.Pick("open artifacts: a link to a document or a board of "+t.PortalHost+" is required (https://"+t.PortalHost+"/a/… or /b/…)",
			"open artifacts: нужна ссылка на документ или доску "+t.PortalHost+" (https://"+t.PortalHost+"/a/… или /b/…)")
	case gitlab:
		first := ""
		if len(t.GitLabHosts) > 0 {
			first = t.GitLabHosts[0]
		}
		return locale.Pick("open gitlab: a link to a GitLab merge request or commit (https://"+first+"/…), or to a GitHub pull request, commit or issue (https://"+t.githubHost()+"/…) is required",
			"open gitlab: нужна ссылка на merge request или коммит GitLab (https://"+first+"/…), либо на pull request, коммит или задачу GitHub (https://"+t.githubHost()+"/…)")
	case task:
		return locale.Pick("open task: a tracker task key is required ("+t.TaskExamples+")", "open task: нужен ключ задачи трекера ("+t.TaskExamples+")")
	case designRef:
		if t.DesignRef == nil {
			return locale.Pick("open design: this machine has no design library", "open design: на этой машине нет библиотеки дизайнов")
		}
		return locale.Pick("open design: no such design; give its id, its folder or a file in it, or its exact title",
			"open design: такого дизайна нет; нужен его id, его папка или файл в ней, или точное название")
	case appRef:
		if t.AppRef == nil {
			return locale.Pick("open app: this machine has no apps", "open app: на этой машине нет приложений")
		}
		return locale.Pick("open app: no such app with a pane view; give its id, <id>/<view> to pick a view (harnessly app list)",
			"open app: такого приложения с видом для панели нет; нужен его id или <id>/<вид> (harnessly app list)")
	}
	return locale.Pick("open "+tab+": a path without \"..\" and control characters is required", "open "+tab+": нужен путь без «..» и управляющих символов")
}

// docHint names every address of a document or a board this machine opens, or says that it has none.
func (t Targets) docHint(hub docsreader.Reader) string {
	var where []string
	if hub.Set() {
		where = append(where, strings.TrimSuffix(hub.URL("x"), "x")+"<slug>")
	}
	if t.ReaderHost != "" {
		where = append(where, "https://"+t.ReaderHost+t.readerPath()+"<slug>")
	}
	if h := nonEmpty(t.PortalHost, t.ArtifactsHost); len(h) > 0 {
		where = append(where, "https://"+h[0]+"/a/<slug>")
	}
	if h := nonEmpty(t.PortalHost, t.BoardsHost); len(h) > 0 {
		where = append(where, "https://"+h[0]+"/b/<slug>?k=<key>")
	}
	if len(where) == 0 {
		return locale.Pick("open artifacts: this machine knows no documents or boards service, so it opens none; a file opens by its path",
			"open artifacts: эта машина не знает сервиса документов или досок и не открывает их; файл открывается по пути")
	}
	list := strings.Join(where, ", ")
	return locale.Pick("open artifacts: this is not the address of a document or a board of this workspace; what opens: "+list,
		"open artifacts: это не адрес документа или доски этого пространства; открываются: "+list)
}

// resolvedFor is the target of the tab for an address a connection or the documents provider reads (open task <url>,
// open artifacts <url>), and the refusal the agent reads when that address needs a sign-in or cannot be framed.
func (t Targets) resolvedFor(tab, text string) (target, refusal string) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	l := t.resolved(ctx, text)
	switch {
	case l.Tab == tab:
		return l.Target, ""
	case l.Tab == "link" && l.Reason == ReasonConnect:
		return "", locale.Pick("open "+tab+": the connection that reads this address needs a sign-in (Settings → Connections)",
			"open "+tab+": подключению, которое читает этот адрес, нужен вход (Настройки → Подключения)")
	case l.Tab == "link" && l.Reason == ReasonAccount:
		return "", locale.Pick("open "+tab+": several connected accounts match; give the person the link to choose one",
			"open "+tab+": подходят несколько аккаунтов; дайте человеку ссылку, чтобы выбрать аккаунт")
	case l.Tab == "link":
		return "", locale.Pick("open "+tab+": this address cannot be shown in the pane; give the person the link", "open "+tab+": этот адрес нельзя показать в панели; дайте человеку ссылку")
	}
	return "", ""
}

func (t Targets) parseOpen(tab, target any) (Command, string) {
	if !IsTabKind(tab) {
		return Command{}, locale.Pick("open: unknown tab, available: ", "open: неизвестная вкладка, доступны ") + strings.Join(Kinds(), ", ")
	}
	name := tab.(string)
	if s, isStr := target.(string); target == nil || (isStr && jsvalue.TrimJS(s) == "") {
		return Command{Kind: "open", Tab: name}, ""
	}
	k := targetOfKind(name)
	if k == none {
		return Command{}, locale.Pick("open "+name+": this tab needs no target", "open "+name+": этой вкладке цель не нужна")
	}
	text, isStr := target.(string)
	if !isStr || jscompat.Len(text) > MaxArg {
		return Command{}, locale.Pick("open "+name+": the target is too long or not a string", "open "+name+": цель слишком длинная или не строка")
	}
	var c, blocked string
	switch k {
	case port:
		c = t.portTarget(text)
		if c == "" && urlTarget(text) != "" {
			target, refusal := t.resolvedFor("task", text)
			if target != "" {
				return Command{Kind: "open", Tab: "task", Target: target}, ""
			}
			blocked = refusal
			if blocked == "" && t.NativeBrowser {
				if address := nativeBrowserTarget(text); address != "" {
					return Command{Kind: "open", Tab: NativeBrowserTab, Target: address}, ""
				}
			}
		}
	case path:
		c = pathTarget(text)
	case doc:
		c = t.docTarget(text)
		if c == "" {
			c, blocked = t.resolvedFor(name, text)
		}
	case gitlab:
		c = t.changeTarget(text)
	case task:
		c = t.taskTarget(text)
		if c == "" {
			c, blocked = t.resolvedFor(name, text)
		}
	case designRef:
		if t.DesignRef != nil && clean(text) {
			c = t.DesignRef(jsvalue.TrimJS(text))
		}
	case appRef:
		if t.AppRef != nil && clean(text) {
			c = t.AppRef(jsvalue.TrimJS(text))
			if c == "" && t.AppWhyNot != nil {
				if why := t.AppWhyNot(jsvalue.TrimJS(text)); why != "" {
					return Command{}, "open app: " + why
				}
			}
		}
	}
	if blocked != "" {
		return Command{}, blocked
	}
	if name == "files" || name == "design" {
		if design, ok := t.DesignOf(jsvalue.TrimJS(text)); ok {
			return design, ""
		}
	}
	if c == "" {
		return Command{}, t.hint(name, k)
	}
	return Command{Kind: "open", Tab: name, Target: c}, ""
}

// DesignOf is the command that opens the file at an absolute path where it belongs when it is a design's: the design's
// tab, on its board (Place) when the path is one. ok is false for a path outside the library: an agent that
// opens `<library>/<id>/project/Board.dc.html` as a file gets the design, not its source.
func (t Targets) DesignOf(p string) (Command, bool) {
	if t.DesignBoard == nil || !strings.HasPrefix(p, "/") || !clean(p) {
		return Command{}, false
	}
	design, board := t.DesignBoard(p)
	if design == "" {
		return Command{}, false
	}
	return Command{Kind: "open", Tab: "design", Target: design, Place: board}, true
}

// Parse reduces a request body to a command the pane knows; the error is the text the agent reads. Unknown keys,
// kinds and values are refused, never passed on.
func (t Targets) Parse(input any) (Command, string) {
	o, ok := input.(*jsvalue.Object)
	if !ok {
		return Command{}, locale.Pick("A command object is required", "Нужен объект команды")
	}
	kind, _ := o.Get("kind")
	switch kind {
	case "open":
		tab, _ := o.Get("tab")
		target, _ := o.Get("target")
		command, refusal := t.parseOpen(tab, target)
		if place, _ := o.Get("place"); refusal == "" && command.Place == "" {
			if text, isText := place.(string); isText && len(text) <= maxPlace {
				command.Place = text
			}
		}
		return command, refusal
	case "show", "hide", "status":
		return Command{Kind: kind.(string)}, ""
	}
	return Command{}, locale.Pick("Unknown command: open, show, hide, status", "Неизвестная команда: open, show, hide, status")
}

// Result is a page's answer to a command, shape-checked, cleaned and clipped: the browser is not trusted.
type Result struct {
	OK      bool
	Message string
	State   *jsvalue.Object // {visible, open, active}; nil when the page sent none
}

// CleanState keeps only a well-formed pane state.
func CleanState(v any) *jsvalue.Object {
	o, ok := v.(*jsvalue.Object)
	if !ok {
		return nil
	}
	var visible any
	if b, isBool := func() (bool, bool) { x, _ := o.Get("visible"); b, ok := x.(bool); return b, ok }(); isBool {
		visible = b
	}
	open := []any{}
	for _, k := range o.Array("open") {
		if IsTabKind(k) {
			open = append(open, k)
		}
	}
	var active any
	if a, _ := o.Get("active"); IsTabKind(a) {
		active = a
	}
	return jsvalue.NewObject("visible", visible, "open", open, "active", active)
}

// ParseResult reads a page's answer; nil when the body is not one.
func ParseResult(input any) *Result {
	o, ok := input.(*jsvalue.Object)
	if !ok {
		return nil
	}
	okv, _ := o.Get("ok")
	b, isBool := okv.(bool)
	mv, _ := o.Get("message")
	m, isStr := mv.(string)
	if !isBool || !isStr {
		return nil
	}
	st, _ := o.Get("state")
	return &Result{OK: b, Message: cleanMessage(m), State: CleanState(st)}
}

var spaces = regexp.MustCompile(jscompat.SpaceClass + `+`)

func cleanMessage(s string) string {
	return jscompat.Slice(jsvalue.TrimJS(spaces.ReplaceAllString(tmux.StripControlChars(s), " ")), MaxMessage)
}

// RateDecision is a sliding window over the times of the commands let through; a refused one is not counted.
func RateDecision(stamps []int64, now int64, limit int, windowMs int64) (bool, []int64) {
	var recent []int64
	for _, s := range stamps {
		if now-s < windowMs {
			recent = append(recent, s)
		}
	}
	if len(recent) >= limit {
		return false, recent
	}
	return true, append(recent, now)
}

// The kinds of addresses (docs/pane-opening.md), each by its exact pattern:
//
//	document       https://<PortalHost|ArtifactsHost>/a/<slug>, https://<ReaderHost><ReaderPath><slug>,
//	               the hub's https://<hub>/agents/docs/<slug> and its old hosts' /a/<slug> (HubReader)    artifacts
//	board          https://<PortalHost|BoardsHost>/b/<slug>[?k=<key>]                                   artifacts
//	stand          https://<one label><StandDomain>/…, no port; ai-… and auth are not stands            browser
//	dev server     http(s)://localhost:<port> (127.0.0.1, 0.0.0.0), a bare port                          browser
//	MR, commit     https://<GitLabHosts>/<project>/-/merge_requests/<n>, /-/commit/<sha>; GitHub's        gitlab
//	task           a TaskKey (PROJ-12), https://<TrackerHosts>/issue/<key>                              task
//
// A document is never the browser: a page of the portal or the platform that is none of these is a plain site.
//
// Classify is the tab a link or a name the agent wrote opens in, by the rules of open: a tracker key is the task tab, a
// GitLab merge request or commit or a GitHub pull request, commit or issue the gitlab tab, a document or a board of the portal the artifacts tab, and any other
// http(s) address the browser. "" for what opens nothing. The chat's chips and the pane's links ask it, so the pane has
// one set of rules for the agent's open command and for what the person clicks.
func (t Targets) Classify(text string) (tab, target string) {
	l := t.ClassifyLink(context.Background(), text)
	return l.Tab, l.Target
}

// ClassifyLink is Classify with the reason an address opens in no tab (Tab "link"). The connections and the documents
// provider are asked after the fixed rules and before the generic site, so an address one of them reads never reaches
// the browser.
func (t Targets) ClassifyLink(ctx context.Context, text string) Link {
	if jscompat.Len(text) > MaxArg {
		return Link{}
	}
	if c := t.taskTarget(text); c != "" {
		return Link{Tab: "task", Target: c}
	}
	if c := t.changeTarget(text); c != "" {
		return Link{Tab: "gitlab", Target: c}
	}
	if c := t.docTarget(text); c != "" {
		return Link{Tab: "artifacts", Target: c}
	}
	if l := t.resolved(ctx, text); l.Tab != "" {
		return l
	}
	if c := t.trackerTask(text); c != "" {
		return Link{Tab: "task", Target: c}
	}
	if c := urlTarget(text); c != "" {
		if u, err := url.Parse(c); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil {
			return Link{Tab: "browser", Target: c}
		}
	}
	return Link{}
}
