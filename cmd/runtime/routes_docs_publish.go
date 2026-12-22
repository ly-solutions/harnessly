package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/apps"
	"github.com/ly-solutions/harnessly/internal/docsreader"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/locale"
)

// `harnessly docs publish` where the command cannot reach the machine agent by itself: in a chat with apps the wall keeps
// agent.json, the machine's token, away (internal/apps/seal.go), and a command on another host has no such file. The
// runtime passes the document on, with the text the command sent: it reads no file for it.
//
//	POST /api/cli/docs/publish {title, format, content, slug?, note?, visibility?, session?, source?{path, cwd}}
//
// answers as the agent's /docs/publish does ({status, body}: the hub's own), the body with the document's `url`; 503
// {code: "no-hub"} on a machine without an agent.
//
// The agent of a chat with apps reads what its apps bring, so it publishes private documents only and writes a new version
// only of a document of its own chat. Who else may see one is the person's word, in «Документы».

const (
	docsPublishPath = "/api/cli/docs/publish"
	docsPublishMax  = 4 << 20
	// The command waits a minute for the runtime.
	docsPublishWait = 55 * time.Second
	// codeNoHub is read by internal/hlcli: the machine has no hub to publish through.
	codeNoHub = "no-hub"
)

type docsPublishBody struct {
	Title      string `json:"title"`
	Format     string `json:"format"`
	Content    string `json:"content"`
	Slug       string `json:"slug,omitempty"`
	Note       string `json:"note,omitempty"`
	Visibility string `json:"visibility,omitempty"`
	Session    string `json:"session,omitempty"`
	Source     *struct {
		Path string `json:"path,omitempty"`
		Cwd  string `json:"cwd,omitempty"`
	} `json:"source,omitempty"`
}

// docsPublishRoutes: ofSession is the conversation of a tab's tmux session, "" for none.
func docsPublishRoutes(d deps, ofSession func(string) string) []gate.Route {
	refuse := func(w http.ResponseWriter, status int, code, text string) {
		secretJSON(w, status, map[string]string{"error": text, "code": code})
	}
	handler := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			refuse(w, http.StatusMethodNotAllowed, "method", "Method not allowed")
			return
		}
		if d.CLI == nil || !d.CLI.OK(r) {
			secretJSON(w, http.StatusForbidden, map[string]string{"error": "Forbidden"})
			return
		}
		var b docsPublishBody
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, docsPublishMax)).Decode(&b) != nil {
			refuse(w, http.StatusBadRequest, "bad-request", locale.Pick("The document was not read: JSON of at most 4 MB is needed", "Документ не прочитан: нужен JSON не больше 4 МБ"))
			return
		}
		if launch, walled := d.CLI.AgentOf(r); walled {
			if b.Visibility != "" && b.Visibility != "private" {
				refuse(w, http.StatusForbidden, "private-only", locale.Pick("The agent of a chat with apps publishes private documents only: publish without --public, and the person opens the access in Documents",
					"Агент чата с приложениями публикует только личные документы: опубликуй без --public, доступ откроет человек в «Документах»"))
				return
			}
			_, own := apps.Open(d.DataDir).Grant(launch)
			ours := func(session string) bool { return own != "" && session != "" && ofSession(session) == own }
			if !ours(b.Session) {
				b.Session = ""
			}
			if b.Slug != "" {
				if had, ok := agent.Published(d.DataDir, b.Slug); !ok || !ours(had.Session) {
					refuse(w, http.StatusForbidden, "not-this-chat", locale.Pick("The agent of a chat with apps writes new versions only of the documents this chat published: publish without --slug to make a new one",
						"Агент чата с приложениями пишет новые версии только тех документов, которые опубликовал этот чат: без --slug получится новый документ"))
					return
				}
			}
		}
		status, raw, err := agent.CallLocalContext(r.Context(), nil, d.DataDir, os.Getenv("RUNTIME_AGENT_TOKEN_HEADER"), "/docs/publish", b, docsPublishWait)
		switch {
		case errors.Is(err, agent.ErrNoAgent):
			refuse(w, http.StatusServiceUnavailable, codeNoHub, locale.Pick("There is no hub on this machine", "На этой машине нет хаба"))
			return
		case err != nil:
			refuse(w, http.StatusBadGateway, "agent", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write(withDocAddress(raw))
	}
	return []gate.Route{{Match: func(r *http.Request) bool { return pathIs(r, docsPublishPath) }, Handler: http.HandlerFunc(handler)}}
}

// withDocAddress puts the document's address into the agent's answer when the hub, an older one, sent none: a command
// behind the wall does not see the files it is told by.
func withDocAddress(raw []byte) []byte {
	var ans struct {
		Status int            `json:"status"`
		Body   map[string]any `json:"body"`
	}
	if json.Unmarshal(raw, &ans) != nil || ans.Status != http.StatusOK {
		return raw
	}
	slug, _ := ans.Body["slug"].(string)
	if had, _ := ans.Body["url"].(string); had != "" || slug == "" {
		return raw
	}
	address := docsreader.SlugAddress(os.Getenv, slug)
	if address == "" {
		return raw
	}
	ans.Body["url"] = address
	if out, err := json.Marshal(ans); err == nil {
		return out
	}
	return raw
}

// publishedDoc is the address of a document published from this machine by its slug, for `harnessly open <slug>`.
func publishedDoc(dataDir string) func(slug string) string {
	return func(slug string) string {
		doc, ok := agent.Published(dataDir, slug)
		if !ok {
			return ""
		}
		if doc.URL != "" {
			return doc.URL
		}
		return docsreader.SlugAddress(os.Getenv, slug)
	}
}
