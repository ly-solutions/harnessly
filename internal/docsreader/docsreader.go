// Package docsreader is where the hub's documents are read: https://<hub>/agents/docs/<slug>. The hub answers a publish
// with that address, the machine's runtime opens it in the pane, the chat makes a card of it. All of them read it here, so
// one address means one document everywhere.
package docsreader

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Path is the reader's path on a hub, before the slug.
const Path = "/agents/docs/"

const (
	// EnvReader is the hub's reader as the hub named it to this machine (https://hub.example.com/agents/docs/), or None
	// when the hub keeps no documents. Unset: a hub that does not say. The runtime sets it from the agent's file
	// (cmd/runtime/hub_links.go); an operator may set it by hand for an older hub.
	EnvReader = "RUNTIME_HUB_DOCS_URL"
	// EnvOldHosts are the hosts of the documents' old address, /a/<slug>, comma separated.
	EnvOldHosts = "RUNTIME_HUB_DOCS_OLD_HOSTS"
	// EnvLinked is the address of the hub this machine's agent is linked to, when that hub keeps the machine's documents and
	// says nothing of them itself, or Elsewhere when the machine is linked and its documents are not that hub's. The runtime
	// sets it from the agent's files (cmd/runtime/hub_links.go) and passes it to every pane, so that `harnessly docs publish`
	// and the pane name one address.
	EnvLinked = "RUNTIME_HUB_DOCS_LINK"
	// Elsewhere is EnvLinked of a hub that only observes the machine.
	Elsewhere = "elsewhere"
	// None is EnvReader of a hub that keeps no documents.
	None = "none"

	envHub = "RUNTIME_HUB_URL"
)

var (
	slugRe = regexp.MustCompile(`^[\w-]+$`)
	oldRe  = regexp.MustCompile(`^/a/([\w-]+)/?$`)
)

// Reader is one hub's reader. The zero Reader reads nothing.
type Reader struct {
	origin, path string
	oldHosts     []string
	// told: the hub itself said that it keeps documents here, not only that the machine belongs to it.
	told bool
}

// Address is the reader of the hub at publicURL, which may have a path; "" for none.
func Address(publicURL string) string {
	base := strings.TrimRight(strings.TrimSpace(publicURL), "/")
	if base == "" {
		return ""
	}
	return base + Path
}

// Of is the reader at an address the slug is put after; the zero Reader for what is not a plain http(s) address.
func Of(address string, oldHosts ...string) Reader {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !strings.HasSuffix(u.Path, "/") {
		return Reader{}
	}
	origin := originOf(u)
	if origin == "" {
		return Reader{}
	}
	r := Reader{origin: origin, path: u.Path}
	for _, h := range oldHosts {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			r.oldHosts = append(r.oldHosts, h)
		}
	}
	return r
}

// FromEnv is the reader of the machine's hub: the one the hub named, else the usual place on the hub's own address. The
// zero Reader without a hub, and for a hub that said it keeps no documents.
func FromEnv(getenv func(string) string) Reader {
	switch told := strings.TrimSpace(getenv(EnvReader)); told {
	case None:
		return Reader{}
	case "":
		hub := getenv(envHub)
		if strings.TrimSpace(hub) == "" {
			hub = getenv(EnvLinked)
		}
		return Of(Address(hub))
	default:
		r := Of(told, strings.Split(getenv(EnvOldHosts), ",")...)
		r.told = r.Set()
		return r
	}
}

// Base is the documents service this machine was given, whose documents are at <base>/a/<slug>: its address, else its
// host; "" for none.
func Base(getenv func(string) string) string {
	for _, name := range []string{"ARTIFACTS_URL", "RUNTIME_ARTIFACTS_URL"} {
		if base := strings.TrimRight(strings.TrimSpace(getenv(name)), "/"); base != "" {
			return base
		}
	}
	host := strings.TrimSpace(getenv("RUNTIME_DOCS_HOST"))
	if host == "" || strings.ContainsAny(host, "/ ") {
		return ""
	}
	return "https://" + host
}

// SlugAddress is where a document published from this machine is read when the hub did not answer with the address: by the
// hub's word on its reader, else on the machine's documents service, else on the hub's own address. "" when nothing says.
// The command that prints it and the runtime that opens it both read it here.
func SlugAddress(getenv func(string) string, slug string) string {
	r := FromEnv(getenv)
	if base := Base(getenv); base != "" && !r.Told() {
		return base + "/a/" + url.PathEscape(slug)
	}
	return r.URL(slug)
}

// Set says whether there is a reader at all.
func (r Reader) Set() bool { return r.origin != "" }

// Told says whether the hub itself said that it keeps documents.
func (r Reader) Told() bool { return r.told }

// Path is the reader's path on its host, where the slug goes: the pane opens a document by it.
func (r Reader) Path() string { return r.path }

// URL is a document's address.
func (r Reader) URL(slug string) string {
	if !r.Set() {
		return ""
	}
	return r.origin + r.path + url.PathEscape(slug)
}

// Slug is the document an address names: the reader's own, or the old /a/<slug> of a host the hub named. "" for any
// other address, the hub's other pages among them.
func (r Reader) Slug(address string) string {
	if !r.Set() {
		return ""
	}
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.User != nil {
		return ""
	}
	if originOf(u) == r.origin {
		if rest, ok := strings.CutPrefix(u.Path, r.path); ok {
			if slug := strings.TrimSuffix(rest, "/"); slugRe.MatchString(slug) {
				return slug
			}
		}
		return ""
	}
	if u.Scheme == "https" && slices.Contains(r.oldHosts, strings.ToLower(u.Host)) {
		if m := oldRe.FindStringSubmatch(u.Path); m != nil {
			return m[1]
		}
	}
	return ""
}

// originOf is scheme://host[:port] in lower case without the scheme's own port; "" for what is not http(s).
func originOf(u *url.URL) string {
	port := u.Port()
	switch {
	case u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http"):
		return ""
	case u.Scheme == "https" && port == "443", u.Scheme == "http" && port == "80":
		port = ""
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return u.Scheme + "://" + host
}
