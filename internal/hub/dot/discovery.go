package dot

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
)

// ReadOption is a route to investigate, not an assertion about what a
// connection contains. The catalog changes independently of a user's cases.
type ReadOption struct {
	ObjectArgument string `json:"objectArgument,omitempty"`
	contextTerms   string
	Via            string `json:"via"`
	Chat           string `json:"chat,omitempty"`
	CheckArguments bool   `json:"checkArguments,omitempty"`
	Connection     string `json:"connection"`
	Name           string `json:"name"`
	Tool           string `json:"tool"`
	Basis          string `json:"basis"`
	Description    string `json:"description,omitempty"`
	score          int
}

// Catalog ranks reads in the currently granted scope. Descriptions and names
// are untrusted metadata only. Never invoke a connector based on a description.
func (s *Service) possibleReads(ctx context.Context, user string, req SearchRequest, observed map[string]bool, known, all []Source) []ReadOption {
	if s.d.Sources == nil {
		return nil
	}
	conns, err := s.d.Sources.OwnConnections(ctx, user)
	if err != nil {
		return nil
	}
	refs, err := s.d.Sources.AgentRefs(ctx, sources.Caller{User: user, Machine: req.MachineID}, conns)
	if err != nil {
		return nil
	}
	eligible, blocked := map[string]bool{}, map[string]bool{}
	for _, src := range all {
		if src.Sensitive {
			blocked[src.Locator] = true
		}
	}
	for _, src := range known {
		if !src.Sensitive {
			eligible[src.Locator] = true
		}
	}
	// Enrich only the concrete expansion tool of a verified event card.
	// Product names and opaque connection ids are not a map of domains.
	cards, _ := s.Cards(ctx, user)
	expand := map[string]ConnectionCard{}
	for _, card := range cards {
		if card.Status == CardVerified && card.Connection != "" && card.Expand != nil && card.Expand.Tool != "" {
			expand[card.Connection] = card
		}
	}
	var ranked []ReadOption
	target := exactObjectLink(req.Query)
	for _, conn := range conns {
		ref := refs[conn.ID]
		if ref == "" || blocked[conn.ID] || blocked[ref] {
			continue
		}
		if req.Scope == ScopeKnown && !eligible[conn.ID] && !eligible[ref] && !observed[conn.ID] && !observed[ref] {
			continue
		}
		specs, err := s.d.Sources.Tools(ctx, conn.ID)
		if err != nil {
			continue
		}
		for _, t := range specs {
			spec := mcpconn.ToolSpec{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema}
			if len(t.Annotations) > 0 && json.Unmarshal(t.Annotations, &spec.Annotations) != nil {
				continue
			}
			// A suggestible read is never an authorization. For an unannotated,
			// read-shaped tool the runtime checks the actual arguments separately.
			check := !mcpconn.ReadOnlyTool(spec)
			if check && !mcpconn.ReadOnlyCall([]mcpconn.ToolSpec{spec}, spec.Name, nil) {
				continue
			}
			basis := "catalog"
			contextTerms := ""
			if card, ok := expand[conn.ID]; ok && card.Expand.Tool == t.Name {
				basis = "verified_card"
				contextTerms = card.Product
				for _, ev := range card.Events {
					contextTerms += " " + ev.Type + " " + ev.Meaning
				}
			}
			if observed[conn.ID] || observed[ref] {
				basis = "related_event"
			}
			ranked = append(ranked, ReadOption{Connection: ref, Name: clip(conn.Name, 90), Tool: clip(t.Name, 140), Description: clip(t.Description, 240), Basis: basis, Via: "mcp", CheckArguments: check, contextTerms: clip(contextTerms, 520), ObjectArgument: target.argument(t.InputSchema)})
		}
	}
	return ranked
}

const recentEvidenceLimit = 160

// discoverEvents reads a bounded, owner-only slice of already delivered
// events. No blind fan-out of an inbound message to all remote providers.
// A match in a room is evidence of that message only. Always distinguish
// archived content, live reads, missing bodies and missing permissions.
func (s *Service) discoverEvents(ctx context.Context, user string, req SearchRequest, srcs, known []Source, resp *SearchResponse) map[string]bool {
	observed := map[string]bool{}
	if s.d.Bus == nil || user == "" {
		return observed
	}
	var allowed []string
	blocked := map[string]bool{}
	for _, src := range srcs {
		if src.Sensitive {
			blocked[src.Locator] = true
		}
	}
	if req.Scope == ScopeKnown {
		for _, src := range known {
			if chat := telegramSourceChat(src); chat != "" && !blocked[src.Locator] {
				allowed = append(allowed, "tg:"+chat)
			}
		}
		if len(allowed) == 0 {
			return observed
		}
	}
	// A typed identifier carries more information than generic words added
	// by a worker. Match the exact identifier even if the customer used
	// synonyms. Never loosen a multi-object query to just one of its objects.
	refs := ExtractRefs(strings.ToUpper(req.Query))
	words := strings.Fields(strings.ToLower(req.Query))
	if len(words) == 0 || len(words) > 12 {
		return observed
	}
	// A broad single short query shouldn't bring unrelated private messages to
	// a worker. For a known source a short lookup can be intentional.
	if req.Scope != ScopeKnown && len(words) == 1 && utf8.RuneCountInString(words[0]) < 3 {
		return observed
	}
	q := eventbus.Query{Owner: user, Before: -1, Limit: recentEvidenceLimit}
	target := exactObjectLink(req.Query)
	if target.path != "" {
		// A full object link is specific enough to inspect a larger page.
		q.Limit = 500
	}
	if len(allowed) > 0 {
		q.ExactThreads = allowed
		q.Sources = []string{"telegram-account"}
	}
	place := SearchedPlace{Title: "Недавние события владельца", Coverage: "journal", Status: "error"}
	events, err := s.d.Bus.List(ctx, q)
	if err != nil {
		place.Why = "Не удалось проверить журнал"
		resp.Searched = append(resp.Searched, place)
		return observed
	}
	load := func(ctx context.Context, page []eventbus.Event) (map[int64]string, error) {
		var seqs []int64
		for _, e := range page {
			if e.Owner != user || blocked[e.Thread] || blocked[e.Connection] || blocked[e.URL] || e.At.UnixMilli() < req.Since || req.Until > 0 && (e.At.UnixMilli() >= req.Until || e.Received.UnixMilli() >= req.Until) {
				continue
			}
			seqs = append(seqs, e.Seq)
		}
		bodies, readErr := s.d.Bus.Contents(ctx, user, seqs)
		if readErr == nil {
			place.Scanned += len(seqs)
			place.Readable += len(bodies)
		}
		return bodies, readErr
	}
	texts, err := load(ctx, events)
	if err != nil {
		place.Why = "Не удалось прочитать журнал"
		resp.Searched = append(resp.Searched, place)
		return observed
	}
	place.Status = "partial"
	place.Why = "Ограниченный журнал. Пустая выборка не исключает ответ в переписке. Проверь оригинал и более поздние изменения."
	local := map[string]bool{}
	var snippets []string
	var ix []int
	perThread := map[string]int{}
	var matches []journalMatch
	if target.path != "" {
		rooms := collectionRooms{}
		inspect := func(page []eventbus.Event, bodies map[int64]string) {
			for _, ev := range page {
				body := bodies[ev.Seq]
				if body == "" {
					continue
				}
				if target.index(body) >= 0 {
					matches = append(matches, journalMatch{event: ev})
					texts[ev.Seq] = body
					continue
				}
				rooms.observe(req, target, ev, body)
			}
		}
		inspect(events, texts)
		// A busy journal can push even a recent reference off the first page.
		// Try just one older page of chat messages in the same granted scope.
		// A timeout here must not lose the results of the primary lookup.
		if len(matches) == 0 && len(events) == q.Limit && req.MachineID != "" {
			older, cancel := context.WithTimeout(ctx, time.Second)
			q.Before = events[len(events)-1].Seq
			q.Types = []string{"chat.message"}
			q.Sources = []string{"telegram-account"}
			if page, err := s.d.Bus.List(older, q); err == nil {
				if bodies, err := load(older, page); err == nil {
					inspect(page, bodies)
					if len(matches) == 1 {
						events = append(events, page...)
						for seq, body := range bodies {
							texts[seq] = body
						}
					}
				}
			}
			cancel()
		}
		if len(matches) == 0 && rooms.hint.Connection != "" {
			resp.NextReads = append(resp.NextReads, rooms.hint)
		}
	} else {
		matches = journalMatches(events, texts, words, refs)
	}
	unanchored := target.path != "" || len(refs) == 0
	if unanchored {
		matches = replyCandidates(events, texts, matches, req.Query, target)
	}
	for _, hit := range matches {
		e := hit.event
		t := texts[e.Seq]
		if e.Connection != "" {
			observed[e.Connection] = true
		}
		key := e.Source + "\x00" + e.Connection + "\x00" + e.Thread
		if perThread[key] >= 3 || len(ix) >= 6 {
			continue
		}
		perThread[key]++
		if !local[key] {
			if opt, ok := localSearchOption(req, e); ok {
				resp.NextReads = append(resp.NextReads, opt)
				local[key] = true
			}
		}
		title := e.Source + " · " + e.Type
		if e.Mine {
			title += " · исходящее"
		}
		snippet := clip(strings.Join(strings.Fields(t), " "), 500)
		h := SearchHit{Actor: clip(e.Actor, 100), Mine: e.Mine, ReplyToRef: hit.parent, Candidate: true, Ref: "event:" + e.ID, Source: "journal", Title: title, Snippet: snippet, At: e.At.UnixMilli(), Evidence: e.ID, Connection: e.Connection, Thread: e.Thread, ReadRef: e.Ref}
		if req.MachineID != "" && e.Machine != "" && req.MachineID != e.Machine {
			h.Connection = ""
			h.ReadRef = ""
		}
		if hit.parent != "" && unanchored {
			h.Evidence = ""
		} else if target.path != "" {
			h.Snippet, h.MultipleLinks = target.excerpt(t)
			if h.MultipleLinks {
				h.Evidence = ""
			}
		}
		if h.Evidence != "" {
			snippets = append(snippets, h.Snippet)
		}
		ix = append(ix, len(resp.Hits))
		resp.Hits = append(resp.Hits, h)
	}
	place.N = len(ix)
	if place.N > 0 {
		place.Status = "hit"
		if req.RunID != "" && len(snippets) > 0 {
			anchor := ""
			if len(refs) == 1 && reIssueKey.FindString(refs[0]) == refs[0] {
				anchor = refs[0]
			}
			payload, _ := json.Marshal(hubproto.AnchoredWitness(req.RunID, anchor, snippets...))
			ev, err := s.RecordRunEvidence(ctx, RunEvidence{UserID: user, RunID: req.RunID, Status: "ok", SourceKind: "journal", ToolName: "event_search", PayloadJSON: string(payload)})
			if err == nil {
				for _, i := range ix {
					if resp.Hits[i].Evidence != "" {
						resp.Hits[i].Evidence = ev.ID
					}
				}
			}
		}
	}
	resp.Searched = append(resp.Searched, place)
	return observed
}
