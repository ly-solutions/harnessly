package main

// Connectors (internal/connectors, docs/connectors.md): mail, calendars, folders, chat bots, feeds and webhooks the person
// connects in Settings → Connections. The page lists the catalog and the connections, connects, checks and removes
// them, and answers the agents' proposed actions outward on the card of their chat. An agent reads through the CLI
// routes and proposes actions there; it can never approve one: the answer is a page route with the person's session.
//
//	GET    <platform>/connectors                          {catalog, connections}
//	POST   <platform>/connectors                          {connector, name, values} → {connection}
//	POST   <platform>/connectors/discover                 {connector, field, values} → {choices} (nothing is kept)
//	POST   <platform>/connectors/<id>/check               → {connection}
//	POST   <platform>/connectors/<id>/reissue             → {connection} with its new generated secrets in shown, once
//	PATCH  <platform>/connectors/<id>                     {name} → {connection}
//	DELETE <platform>/connectors/<id>
//	GET    <platform>/connector-actions[?rev=N]           {proposals, rev}: with rev, waits up to 25 s for a change
//	POST   <platform>/connector-actions/<id>/<approve|decline>  → {proposal}; approve?trust=1 also trusts its recipients
//	GET    <platform>/connector-trusted                   {trusted}: recipients the person lets the agent reach without a card
//	DELETE <platform>/connector-trusted?connection=&key=   takes one back
//	GET    /api/cli/connectors/trusted                    {trusted} (the agent reads, never changes it)
//	GET    <platform>/connector-sends                     {sent} (the journal of sends, newest first)
//	GET    /api/cli/connectors                            {catalog, connections}
//	POST   /api/cli/connectors/read                       {connection, tool, args} → {text, evidenceRef?}
//	POST   <platform>/connector-webhook                    {connection, path, header, body}: a request the hub passed on
//	                                                      from a webhook's address (the machine agent) → {status}
//	GET    <platform>/connectors/trace[/stream]          the developer mode's trace (routes_connector_trace.go)
//	POST   /api/cli/connectors/act                        {connection, action, args, why, wait, id} → {proposal}

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/apps"
	"github.com/ly-solutions/harnessly/internal/asks"
	"github.com/ly-solutions/harnessly/internal/connections"
	"github.com/ly-solutions/harnessly/internal/connectors"
	_ "github.com/ly-solutions/harnessly/internal/connectors/caldav"
	_ "github.com/ly-solutions/harnessly/internal/connectors/folder"
	_ "github.com/ly-solutions/harnessly/internal/connectors/imap"
	"github.com/ly-solutions/harnessly/internal/connectors/mcprecipe"
	_ "github.com/ly-solutions/harnessly/internal/connectors/obsidian"
	_ "github.com/ly-solutions/harnessly/internal/connectors/rss"
	"github.com/ly-solutions/harnessly/internal/connectors/rules"
	"github.com/ly-solutions/harnessly/internal/connectors/telegram"
	"github.com/ly-solutions/harnessly/internal/connectors/tgaccount"
	"github.com/ly-solutions/harnessly/internal/connectors/webhook"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/notifybots"
	"github.com/ly-solutions/harnessly/internal/push"
	"github.com/ly-solutions/harnessly/internal/sameorigin"
	"github.com/ly-solutions/harnessly/internal/wire"
)

const (
	// connectorActWaitMax is how long one CLI request waits for the person's answer; the agent asks again with the id.
	connectorActWaitMax = 50 * time.Second
	connectorCallMax    = 45 * time.Second
)

// connectorListNote goes with the agents' listing: the catalog in it was taken for what is connected.
const connectorListNote = "catalog is what this machine can connect, not what is connected: only connections can be read. " +
	"The person connects an entry themselves in Settings → Connections (signIn: the steps of its sign-in, unavailable: why it cannot be connected here); " +
	"a connection with next still waits for the person"

var (
	connectorsMu  sync.Mutex
	connectorsAll = map[string]*connectors.Service{}
)

// connectorsFor is the one connectors service of a runtime; its sources start with the first call.
func connectorsFor(d deps) *connectors.Service {
	connectorsMu.Lock()
	defer connectorsMu.Unlock()
	if s := connectorsAll[d.DataDir]; s != nil {
		return s
	}
	sec := &connSecrets{store: safeFor(d).store, titleOf: func(name string) string {
		return "connector " + strings.TrimPrefix(name, "connector-")
	}}
	webhook.Base = func() string { return webhookBase(d.DataDir) }
	// The MCP connections of this runtime, for poll recipes: the runtime's one service with the safe, so a
	// server signed in with a key or OAuth answers the poll, and token refreshes share its locks.
	ms := mcpFor(d)
	mcprecipe.Service = ms
	s := connectors.New(filepath.Join(d.DataDir, "connectors"), sec, connections.NewHTTP(nil).Client)
	s.MCP = mcpConnectorDispatch{ms: ms}
	header := os.Getenv("RUNTIME_AGENT_TOKEN_HEADER")
	wireCutover(d, s, header)
	if h, ok := s.Hub.(hubLink); ok {
		go publishLocalLoop(d, h)
	}
	s.Start(context.Background(),
		connectors.Hub(func(ctx context.Context, source, fingerprint string, event json.RawMessage) error {
			err := agent.SendAutomationEvent(ctx, d.DataDir, header, source, fingerprint, event)
			if errors.Is(err, agent.ErrRefused) {
				return fmt.Errorf("%w: %v", connectors.ErrRefused, err)
			}
			return err
		}),
		connectors.Inbox(func() bool { return inboxInstalled(d) }, func() (string, string, bool) { return inboxIngest(d) }, nil),
		rulesFor(d, s).Destination(),
	)
	startManaged(d, s, header)
	if s.Hub != nil {
		go s.RetryHubCreates(context.Background(), time.Minute)
	}
	connectorsAll[d.DataDir] = s
	return s
}

// webhookBase is the public address of this machine's webhooks: its hub's automations hook with the machine's id. The
// hub passes what comes there over the machine's link (connectors.webhook) and keeps nothing; "" without a hub.
func webhookBase(dataDir string) string {
	for _, file := range machineFiles(dataDir) {
		m, err := agent.LoadMachine(file)
		if err != nil || m.HubURL == "" || m.MachineID == "" {
			continue
		}
		return strings.TrimRight(m.HubURL, "/") + "/api/platform/automations/hook/m/" + url.PathEscape(m.MachineID)
	}
	return ""
}

// inboxApp is an installed app that may take signals: ingest is where, secret the name of the token.
type inboxApp struct{ id, ingest, secret string }

// inboxApps are the installed apps whose start-page view is a day feed signed in by the machine (feedSecret,
// docs/apps/day-feed.md), without the ones turned off. agreed leaves out those that wait for the person's agreement.
func inboxApps(d deps, agreed bool) ([]inboxApp, error) {
	list, err := apps.Open(d.DataDir).ListAll()
	if err != nil {
		return nil, err
	}
	var out []inboxApp
	for _, a := range list {
		if a.Off || a.Muted || agreed && a.NeedsConsent() {
			continue
		}
		m := a.LiveManifest()
		for _, v := range m.Views {
			if v.Feed == "" || v.FeedSecret == "" {
				continue
			}
			feed, ok := m.FeedURL(v.Feed)
			if !ok {
				continue
			}
			u, err := url.Parse(feed)
			if err != nil {
				continue
			}
			out = append(out, inboxApp{a.ID, u.Scheme + "://" + u.Host + "/api/ingest", v.FeedSecret})
		}
	}
	return out, nil
}

// inboxInstalled is whether there is an inbox to wait for: also one that cannot take events yet (no agreement, no token)
// or an app list that cannot be read just now. It reads no secret: it is asked for every batch of events.
func inboxInstalled(d deps) bool {
	list, err := inboxApps(d, false)
	return err != nil || len(list) > 0
}

// inboxIngest is where the person's inbox takes signals: /api/ingest of the feed's origin, with the feed's token. ok is
// false while no such app is installed and agreed to, or its secret has no value.
func inboxIngest(d deps) (string, string, bool) {
	list, _ := inboxApps(d, true)
	for _, a := range list {
		if token := revealApp(safeFor(d).store.Local, a.id, []string{a.secret})[a.secret]; token != "" {
			return a.ingest, token, true
		}
	}
	return "", "", false
}

// connectorRefusal answers an error of the service: words for the person and the agent, never a stack.
func connectorRefusal(w http.ResponseWriter, err error) {
	var said *connectors.Said
	switch {
	case errors.As(err, &said):
		secretJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "said", "message": said.Message})
	case errors.Is(err, connectors.ErrUnknown):
		secretJSON(w, http.StatusNotFound, map[string]string{"error": "not-found"})
	case errors.Is(err, connectors.ErrUnknownTool):
		secretJSON(w, http.StatusNotFound, map[string]string{"error": "unknown-tool"})
	case errors.Is(err, connectors.ErrBadArgs):
		secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-args"})
	case errors.Is(err, connectors.ErrNotWaiting):
		secretJSON(w, http.StatusConflict, map[string]string{"error": "not-waiting"})
	default:
		secretJSON(w, http.StatusBadGateway, map[string]string{"error": "failed", "message": connectors.Say(err)})
	}
}

func connectorRoutes(d deps, c *core) []gate.Route {
	svc := connectorsFor(d)
	// A proposal is a push to the person's devices with its buttons.
	var sender *push.Sender
	if c != nil {
		sender = c.push
	}
	approvalPushes := newApprovals(sender, svc, func(conv string) string { return secretIdentity(c, conv).Title })
	if sender != nil {
		svc.OnPropose = approvalPushes.propose
	}
	rulesCore.Store(c)
	ruleEngine := rulesFor(d, svc)
	telegram.SetHooks(telegramHooks(d, c))
	// A Telegram account signed in by its QR code: checked again, so that its label becomes the person's name.
	tgaccount.SetRecheck(func(id string) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, _ = svc.Check(ctx, id)
	})
	// A picture drawn, a clip made or a file the person attached to a chat may be sent from the account, though it is
	// kept inside harnessly's hidden folder.
	tgaccount.SetMediaDirs(imagesDir(d), mediaDir(d), codexImagesDir(d), filepath.Join(d.DataDir, "v2", "uploads"),
		env("RUNTIME_UPLOADS_DIR", filepath.Join(d.DataDir, "uploads")))
	// What messages carry besides text (voices, photos, documents, links) is read here and kept encrypted per owner
	// the key of the model provider is the safe's openrouter-key, used by this machine only.
	tgaccount.SetAttachments(attachEngine(d))
	callers := &callerCache{panes: c.cfg.Tmux, convOf: func(session string) string {
		id, _ := convOf(c, session)
		return id
	}}
	byOf := func(r *http.Request) connectors.By {
		conv, _ := callers.of(r)
		if conv == "" {
			return connectors.By{}
		}
		return connectors.By{Conv: conv, Title: secretIdentity(c, conv).Title}
	}
	base, actionsBase := platformAPI+"/connectors", platformAPI+"/connector-actions"
	sendsBase, cliBase := platformAPI+"/connector-sends", "/api/cli/connectors"
	trustedBase := platformAPI + "/connector-trusted"
	under := func(r *http.Request, p string) (string, bool) {
		for _, prefix := range []string{p + "/", "/agents" + p + "/"} {
			if rest, ok := strings.CutPrefix(r.URL.Path, prefix); ok && rest != "" {
				return rest, true
			}
		}
		return "", false
	}
	pageOK := func(w http.ResponseWriter, r *http.Request) bool {
		if sameorigin.Refuse(w, r) {
			return false
		}
		if !d.SessionOK(r) {
			secretJSON(w, http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
			return false
		}
		return true
	}
	read := func(w http.ResponseWriter, r *http.Request, out any) bool {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil || json.Unmarshal(raw, out) != nil {
			secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
			return false
		}
		return true
	}
	notAllowed := func(w http.ResponseWriter) {
		secretJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
	}
	// listing is the catalog and the connections; the page's also has the step each waits for (a pairing link that is
	// the person's alone, never an agent's).
	listing := func(w http.ResponseWriter, r *http.Request, page bool) {
		list, err := svc.Listed()
		if page {
			list, err = svc.Views(r.Context())
		}
		if err != nil {
			connectorRefusal(w, err)
			return
		}
		var (
			hubAvail   bool
			hubWaiting []connectors.HubWaiting
		)
		if svc.Hub != nil || page {
			hubCtx, hubCancel := context.WithTimeout(r.Context(), 3*time.Second)
			var wg sync.WaitGroup
			if svc.Hub != nil {
				wg.Add(1)
				go func() {
					defer wg.Done()
					list = svc.WithRemoteReads(hubCtx, list)
				}()
			}
			if page {
				wg.Add(2)
				go func() {
					defer wg.Done()
					hubAvail = svc.HubAvailable(hubCtx)
				}()
				go func() {
					defer wg.Done()
					hubWaiting = svc.HubWaitingHere(hubCtx)
				}()
			}
			wg.Wait()
			hubCancel()
		}
		out := map[string]any{
			"catalog":        connectors.Catalog(),
			"connections":    list,
			"ruled":          rules.Connectors(),
			"confirmActions": svc.ConfirmActions != nil && svc.ConfirmActions(),
		}
		if page {
			out["hubConfigured"] = svc.Hub != nil && os.Getenv("RUNTIME_HUB_CUTOVER_NEW") != "off"
			out["hubAvailable"] = hubAvail
			if len(hubWaiting) > 0 {
				out["hubWaiting"] = hubWaiting
			}
		} else {
			out["note"] = connectorListNote
		}
		secretJSON(w, http.StatusOK, out)
	}

	page := func(w http.ResponseWriter, r *http.Request) {
		if !pageOK(w, r) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), connectorCallMax)
		defer cancel()
		rest, sub := under(r, base)
		if !sub {
			switch r.Method {
			case http.MethodGet:
				listing(w, r, true)
			case http.MethodPost:
				var b struct {
					HubStorage bool              `json:"hubStorage"`
					Connector  string            `json:"connector"`
					Name       string            `json:"name"`
					Values     map[string]string `json:"values"`
				}
				if !read(w, r, &b) {
					return
				}
				// Old pages did not disclose transferring keys. Only keyless RSS was unconditionally portable.
				hubStore := (b.HubStorage || b.Connector == "rss") && os.Getenv("RUNTIME_HUB_CUTOVER_NEW") != "off"
				if b.Connector == mcprecipe.ID && !strings.HasPrefix(b.Values["server"], mcpconn.RecipeAccountPrefix) {
					hubStore = false
				}
				conn, err := svc.ConnectNew(ctx, b.Connector, b.Name, b.Values, hubStore)
				if err != nil {
					connectorRefusal(w, err)
					return
				}
				secretJSON(w, http.StatusOK, map[string]any{"connection": conn})
			default:
				notAllowed(w)
			}
			return
		}
		id, verb, _ := strings.Cut(rest, "/")
		switch {
		case id == "discover" && verb == "" && r.Method == http.MethodPost:
			var b struct {
				Connector string            `json:"connector"`
				Field     string            `json:"field"`
				Values    map[string]string `json:"values"`
			}
			if !read(w, r, &b) {
				return
			}
			choices, err := svc.Discover(ctx, b.Connector, b.Field, b.Values)
			if err != nil {
				connectorRefusal(w, err)
				return
			}
			secretJSON(w, http.StatusOK, map[string]any{"choices": choices})
		case verb == "rules":
			connectorRulesRoute(w, r, svc, ruleEngine, id, read)
		case verb == "hub" && r.Method == http.MethodPost:
			var b struct {
				Managed bool `json:"managed"`
				Consent bool `json:"consent"`
			}
			if !read(w, r, &b) {
				return
			}
			hctx, hcancel := context.WithTimeout(r.Context(), 90*time.Second)
			defer hcancel()
			var conn connectors.Conn
			var err error
			if b.Managed {
				conn, err = svc.ToHub(hctx, id, b.Consent)
			} else {
				conn, err = svc.FromHub(hctx, id)
			}
			if err != nil {
				hubRefusal(w, err)
				return
			}
			if views, verr := svc.Views(r.Context()); verr == nil {
				for _, v := range views {
					if v.ID == conn.ID {
						conn = v
					}
				}
			}
			secretJSON(w, http.StatusOK, map[string]any{"connection": conn})
		case verb == "hub/merge" && r.Method == http.MethodPost:
			var b struct {
				Connection string `json:"connection"`
			}
			if !read(w, r, &b) {
				return
			}
			if err := svc.MergeHub(ctx, id, b.Connection); err != nil {
				hubRefusal(w, err)
				return
			}
			secretJSON(w, http.StatusOK, map[string]any{"removed": true})
		case verb == "hub/move" && r.Method == http.MethodPost:
			// id is the hub's connection here: one of another machine that waits for it (stage 5).
			if err := svc.MoveHere(ctx, id); err != nil {
				hubRefusal(w, err)
				return
			}
			secretJSON(w, http.StatusOK, map[string]any{"moved": true})
		case verb == "hub/signin" && r.Method == http.MethodPost:
			u, err := hubSignin(ctx, d, svc, id)
			if err != nil {
				hubRefusal(w, err)
				return
			}
			secretJSON(w, http.StatusOK, map[string]any{"url": u})
		case verb == "check" && r.Method == http.MethodPost:
			conn, err := svc.Check(ctx, id)
			if err != nil {
				connectorRefusal(w, err)
				return
			}
			secretJSON(w, http.StatusOK, map[string]any{"connection": conn})
		case verb == "reissue" && r.Method == http.MethodPost:
			conn, err := svc.Reissue(id)
			if err != nil {
				connectorRefusal(w, err)
				return
			}
			secretJSON(w, http.StatusOK, map[string]any{"connection": conn})
		case verb == "" && r.Method == http.MethodPatch:
			var b struct {
				Name string `json:"name"`
			}
			if !read(w, r, &b) {
				return
			}
			conn, err := svc.Rename(id, b.Name)
			if err != nil {
				connectorRefusal(w, err)
				return
			}
			secretJSON(w, http.StatusOK, map[string]any{"connection": conn})
		case verb == "" && r.Method == http.MethodDelete:
			if err := svc.Remove(id); err != nil {
				connectorRefusal(w, err)
				return
			}
			ruleEngine.Forget(id)
			secretJSON(w, http.StatusOK, map[string]bool{"ok": true})
		default:
			notAllowed(w)
		}
	}

	actions := func(w http.ResponseWriter, r *http.Request) {
		if !pageOK(w, r) {
			return
		}
		rest, sub := under(r, actionsBase)
		if !sub {
			if r.Method != http.MethodGet {
				notAllowed(w)
				return
			}
			// ?rev=N waits until the revision moves from N (at most 25 s): the chat's card follows without polling.
			if v := r.URL.Query().Get("rev"); v != "" {
				after, _ := strconv.ParseUint(v, 10, 64)
				svc.WaitRev(r.Context(), after, 25*time.Second)
			}
			// pushAsk: the chats whose agent asks the person to turn notifications on; pushDevices: how many devices get
			// them, so a chat with a card offers to turn them on when none does.
			secretJSON(w, http.StatusOK, map[string]any{"proposals": svc.Proposals(), "rev": strconv.FormatUint(svc.Rev(), 10),
				"pushAsk": approvalPushes.asking(), "pushDevices": approvalPushes.deviceCount()})
			return
		}
		id, verb, _ := strings.Cut(rest, "/")
		if r.Method != http.MethodPost || (verb != "approve" && verb != "decline") {
			notAllowed(w)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), connectorCallMax)
		defer cancel()
		var p connectors.Proposal
		var err error
		if verb == "approve" && r.URL.Query().Get("trust") == "1" {
			p, err = svc.AnswerTrusting(ctx, id)
		} else {
			p, err = svc.Answer(ctx, id, verb == "approve")
		}
		if err != nil {
			connectorRefusal(w, err)
			return
		}
		agent.Log("info", "connectors: the person answered an action", agent.F{K: "proposal", V: id}, agent.F{K: "state", V: p.State})
		secretJSON(w, http.StatusOK, map[string]any{"proposal": p})
	}

	trusted := func(w http.ResponseWriter, r *http.Request) {
		if !pageOK(w, r) {
			return
		}
		switch r.Method {
		case http.MethodGet:
		case http.MethodDelete:
			q := r.URL.Query()
			if err := svc.Untrust(q.Get("connection"), q.Get("key")); err != nil {
				connectorRefusal(w, err)
				return
			}
			agent.Log("info", "connectors: the person took a trust back", agent.F{K: "connection", V: q.Get("connection")})
		default:
			notAllowed(w)
			return
		}
		list, err := svc.TrustedList()
		if err != nil {
			connectorRefusal(w, err)
			return
		}
		secretJSON(w, http.StatusOK, map[string]any{"trusted": list})
	}

	sends := func(w http.ResponseWriter, r *http.Request) {
		if !pageOK(w, r) {
			return
		}
		if r.Method != http.MethodGet {
			notAllowed(w)
			return
		}
		list, err := svc.Journal(200)
		if err != nil {
			connectorRefusal(w, err)
			return
		}
		secretJSON(w, http.StatusOK, map[string]any{"sent": list})
	}

	// incoming is a request the hub passed on from a webhook's address, through the machine agent (its session): the
	// answer is always 200 with the status the hub gives the sender, so the agent hands it back as it is. The body and
	// the path's secret are never logged.
	incoming := func(w http.ResponseWriter, r *http.Request) {
		if !pageOK(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			notAllowed(w)
			return
		}
		var b struct {
			Connection string            `json:"connection"`
			Path       string            `json:"path"`
			Header     map[string]string `json:"header"`
			Body       []byte            `json:"body"`
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 2*webhook.MaxBody))
		if err != nil || json.Unmarshal(raw, &b) != nil {
			secretJSON(w, http.StatusOK, map[string]int{"status": http.StatusBadRequest})
			return
		}
		if len(b.Body) > webhook.MaxBody {
			secretJSON(w, http.StatusOK, map[string]int{"status": http.StatusRequestEntityTooLarge})
			return
		}
		h := http.Header{}
		for k, v := range b.Header {
			h.Set(k, v)
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		n, err := svc.Receive(ctx, b.Connection, connectors.Incoming{Header: h, Body: b.Body, Path: b.Path})
		status := http.StatusAccepted
		switch {
		case err == nil:
		case errors.Is(err, connectors.ErrDuplicate):
			status = http.StatusOK
		case errors.Is(err, connectors.ErrUnauthorized), errors.Is(err, connectors.ErrUnknown):
			// An unknown connection answers as a wrong secret: the address says nothing of what exists.
			status = http.StatusUnauthorized
		case errors.Is(err, connectors.ErrBadArgs):
			status = http.StatusBadRequest
		default:
			status = http.StatusServiceUnavailable
			agent.Log("warn", "connectors: a webhook request not kept", agent.F{K: "connection", V: b.Connection}, agent.F{K: "error", V: connectors.Say(err)})
		}
		agent.Log("info", "connectors: a webhook request", agent.F{K: "connection", V: b.Connection}, agent.F{K: "status", V: status}, agent.F{K: "events", V: n})
		secretJSON(w, http.StatusOK, map[string]int{"status": status})
	}

	cli := func(w http.ResponseWriter, r *http.Request) {
		if d.CLI == nil || !d.CLI.OK(r) {
			secretJSON(w, http.StatusForbidden, map[string]string{"error": "Forbidden"})
			return
		}
		rest, _ := under(r, cliBase)
		switch {
		case rest == "" && r.Method == http.MethodGet:
			listing(w, r, false)
		case rest == "trusted" && r.Method == http.MethodGet:
			list, err := svc.TrustedList()
			if err != nil {
				connectorRefusal(w, err)
				return
			}
			secretJSON(w, http.StatusOK, map[string]any{"trusted": list})
		case rest == "read" && r.Method == http.MethodPost:
			var b struct {
				RunID      string            `json:"runId"`
				Proof      string            `json:"proof"`
				Connection string            `json:"connection"`
				Tool       string            `json:"tool"`
				Args       map[string]string `json:"args"`
			}
			if !read(w, r, &b) {
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), connectorCallMax)
			defer cancel()
			if strings.HasPrefix(b.RunID, "dr_probe_") {
				req, _ := json.Marshal(hubproto.ConnectorWitness{RunID: b.RunID, Proof: b.Proof, Connection: b.Connection, Tool: b.Tool, ArgumentsDigest: hubproto.ConnectorArgumentsDigest(b.Args)})
				status, _, err := agent.CallLocal(nil, d.DataDir, os.Getenv("RUNTIME_AGENT_TOKEN_HEADER"), agent.RoutinesRoute, hubproto.RoutinesCall{Op: "dot_read_check", Body: req}, 2*time.Second)
				if err != nil || status != http.StatusOK {
					secretJSON(w, http.StatusConflict, map[string]string{"error": "Недоступный или повторный запрос, либо исчерпан лимит. Заверши проверку с указанием пробела."})
					return
				}
			}
			text, err := svc.ReadRouted(ctx, b.Connection, b.Tool, b.Args)
			answer := map[string]string{"text": text}
			if b.RunID != "" && b.Proof != "" {
				// Only fingerprint a successful answer. Never send message bodies or
				// connector arguments through the routines endpoint.
				receipt := hubproto.ConnectorWitness{RunID: b.RunID, Proof: b.Proof, Connection: b.Connection, Tool: b.Tool, ArgumentsDigest: hubproto.ConnectorArgumentsDigest(b.Args), Status: "error"}
				if err == nil {
					receipt.Status = "ok"
					receipt.Result = hubproto.Witness(b.RunID, strings.Split(text, "\n")...)
				}
				raw, _ := json.Marshal(receipt)
				// A disconnected or older hub must not prevent a successful local read.
				status, ack, callErr := agent.CallLocal(nil, d.DataDir, os.Getenv("RUNTIME_AGENT_TOKEN_HEADER"), agent.RoutinesRoute, hubproto.RoutinesCall{Op: "dot_read_witness", Body: raw}, 2*time.Second)
				if err == nil && callErr == nil && status == http.StatusOK {
					if id := hubproto.ReadReceiptID(ack); id != "" {
						answer["evidenceRef"] = id
					}
				}
			}
			if err != nil {
				connectorRefusal(w, err)
				return
			}
			secretJSON(w, http.StatusOK, answer)
		case rest == "act" && r.Method == http.MethodPost:
			var b struct {
				Connection string            `json:"connection"`
				Action     string            `json:"action"`
				Args       map[string]string `json:"args"`
				Why        string            `json:"why"`
				Wait       float64           `json:"wait"`
				// ID is the proposal a repeated request keeps waiting on.
				ID string `json:"id"`
				// Notify is where the push about the card goes (a device id, last, mobile, all, none).
				Notify string `json:"notify"`
			}
			if !read(w, r, &b) {
				return
			}
			wait := max(min(time.Duration(b.Wait*float64(time.Second)), connectorActWaitMax), 0)
			if b.ID == "" {
				by := byOf(r)
				by.Notify = b.Notify
				p, err := svc.ProposeRouted(r.Context(), b.Connection, b.Action, b.Args, b.Why, by)
				if err != nil {
					connectorRefusal(w, err)
					return
				}
				agent.Log("info", "connectors: an agent proposed an action", agent.F{K: "proposal", V: p.ID}, agent.F{K: "action", V: p.Action}, agent.F{K: "conv", V: p.Conv})
				b.ID = p.ID
			}
			p, err := svc.Wait(r.Context(), b.ID, wait)
			if err != nil {
				connectorRefusal(w, err)
				return
			}
			secretJSON(w, http.StatusOK, map[string]any{"proposal": p})
		case rest == "presets" && r.Method == http.MethodGet:
			cliConnectorPresets(w, d)
		case rest == "trigger" && r.Method == http.MethodPost:
			cliConnectorTrigger(w, r, d, svc, byOf)
		default:
			notAllowed(w)
		}
	}

	pushed := pushRoutes(d, approvalPushes, func(r *http.Request) string { conv, _ := callers.of(r); return conv })

	// The developer mode's trace first: its paths are under the connections' own.
	pushed = append(connectorTraceRoutes(d), pushed...)
	return append(pushed, []gate.Route{
		{Match: func(r *http.Request) bool { _, ok := under(r, base); return pathIs(r, base) || ok }, Handler: http.HandlerFunc(page)},
		{Match: func(r *http.Request) bool { _, ok := under(r, actionsBase); return pathIs(r, actionsBase) || ok }, Handler: http.HandlerFunc(actions)},
		{Match: func(r *http.Request) bool { return pathIs(r, sendsBase) }, Handler: http.HandlerFunc(sends)},
		{Match: func(r *http.Request) bool { return pathIs(r, trustedBase) }, Handler: http.HandlerFunc(trusted)},
		{Match: func(r *http.Request) bool { return pathIs(r, platformAPI+"/connector-webhook") }, Handler: http.HandlerFunc(incoming)},
		managedRoutes(d)[0],
		{Match: func(r *http.Request) bool { _, ok := under(r, cliBase); return pathIs(r, cliBase) || ok }, Handler: http.HandlerFunc(cli)},
	}...)
}

// telegramChatLink is the address of a chat of this machine on its hub, the same the hub gives its chats
// (<hub>/agents/?c=agent:<machine>:<chat>); nil-safe: "" when the machine is not a hub's (no button then).
func telegramChatLink(d deps) func(conv string) string {
	return func(conv string) string {
		if conv == "" {
			return ""
		}
		for _, file := range machineFiles(d.DataDir) {
			m, err := agent.LoadMachine(file)
			if err != nil || m.MachineID == "" || m.HubURL == "" {
				continue
			}
			return strings.TrimRight(m.HubURL, "/") + "/agents/?c=" + url.QueryEscape("agent:"+m.MachineID+":"+conv)
		}
		return ""
	}
}

// telegramHooks are what the Telegram bot connector needs of the runtime: the person's message into a chat (as theirs,
// from the device "telegram"), the quiet hours of the asks' settings, a link back to harnessly, the person's language.
func telegramHooks(d deps, c *core) telegram.Hooks {
	return telegram.Hooks{
		ToChat: func(ctx context.Context, conv, text string) error {
			rt := (peerLocal{c: c}).rt()
			if rt == nil {
				return errNoCore
			}
			raw := make([]byte, 8)
			_, _ = rand.Read(raw)
			id := "tg-" + hex.EncodeToString(raw)
			res := rt.Do(ctx, "telegram", wire.SendCmd{OpID: id, ClientID: id, ConversationID: conv, Text: text,
				AttachmentIDs: []string{}, Mode: wire.ModeQueue, Kind: wire.KindPrompt})
			if res.R == wire.ResultRefused {
				return errors.New("the chat did not take the message")
			}
			return nil
		},
		Quiet: func(t time.Time) bool {
			set, err := asks.OpenSettings(d.DataDir).Get()
			return err == nil && set.Quiet.InQuiet(t)
		},
		Open: telegramChatLink(d),
		Taken: func(botID int64) bool {
			bots, err := notifybots.Open(d.DataDir).List()
			if err != nil {
				return false
			}
			for _, b := range bots {
				if b.TelegramID == botID {
					return true
				}
			}
			return false
		},
		Russian: func() bool { return locale.Pick("en", "ru") == "ru" },
	}
}

// recipeMCP is what poll recipes call: the runtime's MCP service, credentials and all.
func recipeMCP(d deps) mcprecipe.MCP { return mcpFor(d) }

// mcpConnectorDispatch routes `mcp-<id>` / `mcp-<slug>` requests in `connector read` and `connector act`
// directly to the runtime's local MCP service.
type mcpConnectorDispatch struct {
	ms *mcpconn.Service
}

func (m mcpConnectorDispatch) ResolveMCP(ctx context.Context, ref string) (connectors.MCPServerRef, error) {
	if m.ms == nil {
		return connectors.MCPServerRef{}, connectors.ErrUnknown
	}
	trimmed := strings.TrimPrefix(strings.TrimSpace(ref), "mcp-")
	if trimmed == "" {
		return connectors.MCPServerRef{}, connectors.ErrUnknown
	}
	list, err := m.ms.List()
	if err != nil {
		return connectors.MCPServerRef{}, err
	}
	var srv mcpconn.Server
	found := false
	for _, s := range list {
		if s.Owner == "" && s.ID == trimmed {
			srv, found = s, true
			break
		}
	}
	if !found {
		for _, s := range list {
			if s.Owner == "" && (s.Is(trimmed) || s.CatalogID == trimmed) {
				srv, found = s, true
				break
			}
		}
	}
	if !found {
		return connectors.MCPServerRef{}, connectors.ErrUnknown
	}
	if !srv.Enabled || srv.State == mcpconn.StateSignIn || srv.State == mcpconn.StateDenied {
		return connectors.MCPServerRef{}, connectors.Sayf("MCP connection %s (%s) is off or needs sign-in", srv.Name, ref)
	}
	if srv.Transport == mcpconn.API {
		return connectors.MCPServerRef{}, connectors.Sayf("%s is an HTTP API, not an MCP tool server: use api_request", srv.Name)
	}
	specs, err := m.ms.ToolSpecsExact(ctx, srv.ID)
	tools := make([]connectors.MCPToolSpec, 0, len(specs))
	if err == nil {
		for _, t := range specs {
			tools = append(tools, connectors.MCPToolSpec{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema})
		}
	} else if len(srv.Tools) > 0 {
		for _, t := range srv.Tools {
			tools = append(tools, connectors.MCPToolSpec{Name: t.Name, Description: t.Description})
		}
	} else {
		return connectors.MCPServerRef{}, err
	}
	return connectors.MCPServerRef{ID: srv.ID, Slug: srv.Slug, Name: srv.Name, Tools: tools}, nil
}

func (m mcpConnectorDispatch) CallMCP(ctx context.Context, id, tool string, args json.RawMessage) (string, error) {
	if m.ms == nil {
		return "", connectors.ErrUnknown
	}
	raw, err := m.ms.CallToolExact(ctx, id, tool, args)
	if err != nil {
		return "", err
	}
	raw = m.ms.Redact(id, raw)
	var r struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return strings.TrimSpace(string(raw)), nil
	}
	var parts []string
	for _, c := range r.Content {
		if c.Text != "" {
			parts = append(parts, c.Text)
		}
	}
	text := strings.TrimSpace(strings.Join(parts, "\n"))
	if text == "" {
		text = strings.TrimSpace(string(raw))
	}
	if r.IsError {
		return "", connectors.Sayf("%s", text)
	}
	return text, nil
}
