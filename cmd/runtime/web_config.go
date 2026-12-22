package main

import (
	"encoding/json"
	"html"
	"os"
	"strings"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/workspaceui"
)

// pageConfig is what the page needs to know about this installation, written into <meta name="hl-config"> when the
// runtime serves index.html (web/app/platform/config.ts reads it). It names services and copy only; no token is in it.
type pageConfig struct {
	WorkspaceExtension *workspaceui.Manifest `json:"workspaceExtension,omitempty"`
	ProductName        string                `json:"productName"`
	DesignName         string                `json:"designName"`
	MarkURL            *string               `json:"markUrl"`
	Locale             string                `json:"locale"`
	ArtifactsURL       *string               `json:"artifactsUrl"`
	BoardsURL          *string               `json:"boardsUrl"`
	ReaderURL          *string               `json:"readerUrl"`
	StandDomain        *string               `json:"standDomain"`
	StandSignInHosts   []string              `json:"standSignInHosts"`
	PaneHosts          []string              `json:"paneHosts"`
	DefaultPins        []pagePin             `json:"defaultPins"`
	People             map[string]string     `json:"people"`
	TrackerIssueURL    *string               `json:"trackerIssueUrl"`
	TrackerHosts       []string              `json:"trackerHosts"`
	TaskKeyPattern     string                `json:"taskKeyPattern,omitempty"`
	GitlabHosts        []string              `json:"gitlabHosts"`
	// ConnectionHosts are the hosts (host[:port], lower case) of the connections with issues or pages, the deployment's
	// and the person's (Settings → Connections), as they are when the page loads: their links get a preview
	// (<platform>/link-meta?url=) and an issue opens as a task card (<platform>/connections/resolve?url= names the
	// connection and the key for <platform>/task?key=&conn=).
	ConnectionHosts    []string        `json:"connectionHosts"`
	LayoutKey          string          `json:"layoutKey"`
	LaunchDefaultsKey  string          `json:"launchDefaultsKey"`
	SpeedPosthogHost   *string         `json:"speedPosthogHost"`
	SpeedPosthogKey    *string         `json:"speedPosthogKey"`
	Features           map[string]bool `json:"features"`
	UploadHeaderPrefix string          `json:"uploadHeaderPrefix"`
	GithubHost         string          `json:"githubHost"`
	Copy               map[string]any  `json:"copy,omitempty"`
	// HubURL is the public address of the hub this machine is connected to (RUNTIME_HUB_URL), without a trailing slash;
	// null for a runtime no hub carries. The page links back to the hub and signs out there.
	HubURL *string `json:"hubUrl"`
	// HubLink is where the page's «Хаб» link leads: RUNTIME_HUB_LINK, else the hub carrying this runtime. A machine no hub
	// carries can link to one without RUNTIME_HUB_URL, which would close the first-run setup and the chat's terminal.
	HubLink *string `json:"hubLink"`
	// HubAnalytics (RUNTIME_HUB_ANALYTICS=on with a hub) says the personal statistics screen takes its figures from the
	// hub and the runtime builds no usage report of its own. Absent while off, so the page config is unchanged.
	HubAnalytics bool `json:"hubAnalytics,omitempty"`
}

// pagePin is a page every person finds pinned in the browser tab until they change their pins.
type pagePin struct {
	Text string `json:"text"`
	Name string `json:"name,omitempty"`
}

// defaultPins reads RUNTIME_DEFAULT_PINS: comma separated `address` or `address=Name`.
func defaultPins(v string) []pagePin {
	out := []pagePin{}
	for _, item := range splitList(v) {
		text, name, _ := strings.Cut(item, "=")
		if text = strings.TrimSpace(text); text != "" {
			out = append(out, pagePin{Text: text, Name: strings.TrimSpace(name)})
		}
	}
	return out
}

// list is never null in the JSON: the page reads these as arrays.
func list(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func optional(v string) *string {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	return &v
}

// pageFeatures are the optional parts of the page (RUNTIME_WEB_FEATURES, comma separated): chats (an OpenWebUI next to
// the runtime), efficiency (the team report), vault (the password safe), design (the design library tab of the old
// panel), languages (more interface languages), and unified-connections (the connections screen with accounts apart
// from the catalog and strict account choice; on unless the list names it with a minus, "-unified-connections").
// Unknown names are ignored, including next-ui (the new interface is now the only interface).
func pageFeatures(list string) map[string]bool {
	out := map[string]bool{
		"chats": false, "efficiency": false, "vault": false, "design": false, "languages": false,
		"unified-connections": true,
	}
	for _, name := range splitList(list) {
		on := !strings.HasPrefix(name, "-")
		name = strings.TrimPrefix(name, "-")
		if _, known := out[name]; known {
			out[name] = on
		}
	}
	return out
}

func pageConfigFromEnv() pageConfig {
	docsOrigin := ""
	if host := strings.TrimSpace(os.Getenv("RUNTIME_DOCS_HOST")); host != "" {
		docsOrigin = "https://" + host
	}
	c := pageConfig{
		ProductName: env("RUNTIME_APP_NAME", "harnessly"),
		DesignName:  env("RUNTIME_DESIGN_NAME", "Sinopia Studio"),
		MarkURL:     optional(appMark()),
		// Empty while RUNTIME_LOCALE is not set: the page then speaks the person's browser language.
		Locale:            strings.TrimSpace(os.Getenv("RUNTIME_LOCALE")),
		ArtifactsURL:      optional(env("RUNTIME_ARTIFACTS_URL", docsOrigin)),
		BoardsURL:         optional(env("RUNTIME_BOARDS_URL", docsOrigin)),
		StandDomain:       optional(os.Getenv("RUNTIME_STAND_DOMAIN")),
		StandSignInHosts:  list(splitList(os.Getenv("RUNTIME_PREVIEW_SIGN_IN_HOSTS"))),
		PaneHosts:         list(splitList(os.Getenv("RUNTIME_PANE_HOSTS"))),
		DefaultPins:       defaultPins(os.Getenv("RUNTIME_DEFAULT_PINS")),
		People:            people(os.Getenv("RUNTIME_PEOPLE")),
		TrackerHosts:      list(displayTrackerHosts()),
		GitlabHosts:       list(gitlabHostsOrPublic()),
		ConnectionHosts:   []string{},
		LayoutKey:         env("RUNTIME_LAYOUT_KEY", "layout"),
		LaunchDefaultsKey: env("RUNTIME_LAUNCH_DEFAULTS_KEY", "launchDefaults"),
		SpeedPosthogHost:  optional(os.Getenv("RUNTIME_SPEED_POSTHOG_HOST")),
		SpeedPosthogKey:   optional(os.Getenv("RUNTIME_SPEED_POSTHOG_KEY")),
		Features:          pageFeatures(os.Getenv("RUNTIME_WEB_FEATURES")),
	}
	c.GithubHost = githubFromEnv().Web
	c.HubURL = optional(strings.TrimRight(strings.TrimSpace(os.Getenv("RUNTIME_HUB_URL")), "/"))
	c.HubLink = c.HubURL
	c.HubAnalytics = hubAnalytics()
	if link := strings.TrimRight(strings.TrimSpace(os.Getenv("RUNTIME_HUB_LINK")), "/"); link != "" {
		c.HubLink = &link
	}
	if prefixes := splitList(env("RUNTIME_UPLOAD_HEADER_PREFIXES", "x-harnessly-")); len(prefixes) > 0 {
		c.UploadHeaderPrefix = prefixes[0]
	}
	if host := strings.TrimSpace(os.Getenv("RUNTIME_PLATFORM_HOST")); host != "" {
		c.ReaderURL = optional("https://" + host + env("RUNTIME_DOCS_READER_PATH", "/agents/docs/") + "{slug}")
	} else if hub := hubReader(); hub.Set() {
		c.ReaderURL = optional(strings.TrimSuffix(hub.URL("x"), "x") + "{slug}")
	}
	if issue := strings.TrimSpace(os.Getenv("RUNTIME_TRACKER_ISSUE_URL")); issue != "" {
		c.TrackerIssueURL = &issue
	} else if base := displayTrackerURL(); base != "" {
		c.TrackerIssueURL = optional(base + "/issue/{key}")
	}
	if re := strings.TrimSpace(os.Getenv("RUNTIME_TASK_KEY_RE")); re != "" {
		c.TaskKeyPattern = strings.TrimSuffix(strings.TrimPrefix(re, "^"), "$")
	}
	if path := os.Getenv("RUNTIME_UI_EXTENSIONS_FILE"); path != "" {
		data, err := os.ReadFile(path)
		if err == nil {
			c.WorkspaceExtension, err = workspaceui.Parse(string(data))
		}
		if err != nil {
			agent.Log("warn", "web: ignoring invalid workspace extension", agent.F{K: "err", V: err.Error()})
		}
	}
	if path := os.Getenv("RUNTIME_WEB_COPY_FILE"); path != "" {
		if raw, err := os.ReadFile(path); err != nil {
			agent.Log("warn", "web: the copy file is unreadable", agent.F{K: "err", V: err.Error()})
		} else if err := json.Unmarshal(raw, &c.Copy); err != nil {
			agent.Log("warn", "web: the copy file is not JSON", agent.F{K: "err", V: err.Error()})
		}
	}
	return c
}

// pageConfigMeta is the meta tag's escaped content.
func pageConfigMeta(c pageConfig) string {
	raw, err := json.Marshal(c)
	if err != nil {
		return "{}"
	}
	return html.EscapeString(string(raw))
}
