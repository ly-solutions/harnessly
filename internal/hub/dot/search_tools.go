package dot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
)

// The broad tools of Metis vNext: one federated search that goes first where the answer was found before, and one
// write that stands on evidence and answers with the collisions the hub counted. Both are built so that a cheap model
// has no reason to search «just in case»: the answer says which of the needs are filled, how many new places a wider
// search would reach (expected_new), and whether to stop; a repeat of the same search is answered from the hub's
// memory of it (cached_same_as) and charges nothing.

// SourceSearcher searches one place for a query: the adapter of a connector (a chat on the person's machine, mail, a
// calendar, a disk, a tracker). The hub keeps one per kind of place; a place with no adapter is told as skipped.
type SourceSearcher func(ctx context.Context, userID string, src Source, query string, since, until int64) ([]SearchHit, error)

// SetSourceSearcher plugs the adapter that searches places outside the hub. The default adapter only searches unambiguous Telegram chats.
func (s *Service) SetSourceSearcher(fn SourceSearcher) { s.sourceSearcher = fn }

// Scopes of a federated search.
const (
	ScopeKnown = "known" // only the places linked to `about` and its spheres
	ScopeAuto  = "auto"  // known first; wider only when the needs are not filled
	ScopeWide  = "wide"  // every place with an adapter
)

const (
	searchPlacesMax  = 8 // places asked in one call beyond the hub itself
	searchHitsMax    = 10
	searchEnoughHits = 3
)

// SearchHit is one find, in one shape whatever the place.
type SearchHit struct {
	MultipleLinks bool   `json:"multipleLinks,omitempty"` // a digest points to an object, never proves its outcome
	Actor         string `json:"actor,omitempty"`
	Mine          bool   `json:"mine,omitempty"`
	ReplyToRef    string `json:"replyToRef,omitempty"` // a direct, same-account reply; never proof of an outcome
	Connection    string `json:"connection,omitempty"`
	Thread        string `json:"thread,omitempty"`
	ReadRef       string `json:"readRef,omitempty"`
	Candidate     bool   `json:"candidate,omitempty"` // context only, never automatic confirmation
	Ref           string `json:"ref"`
	SourceID      string `json:"sourceId,omitempty"`
	Source        string `json:"source"`
	Title         string `json:"title"`
	Snippet       string `json:"snippet,omitempty"`
	At            int64  `json:"at,omitempty"`
	EndAt         int64  `json:"endAt,omitempty"`
	Local         string `json:"local,omitempty"`
	Link          string `json:"link,omitempty"`
	CaseID        string `json:"caseId,omitempty"`
	Evidence      string `json:"evidence,omitempty"` // the id to cite in note and report
}

// SearchedPlace is one place the search asked, and what it said.
type SearchedPlace struct {
	Coverage string `json:"coverage,omitempty"`
	Scanned  int    `json:"scanned,omitempty"`
	Readable int    `json:"readable,omitempty"`
	SourceID string `json:"sourceId,omitempty"`
	Title    string `json:"title"`
	Status   string `json:"status"` // hit | empty | error | skipped | signin
	N        int    `json:"n"`
	Why      string `json:"why,omitempty"`
	Read     string `json:"read,omitempty"`
}

// SearchSlot is a filled need.
type SearchSlot struct {
	Value    string `json:"value"`
	Ref      string `json:"ref"`
	Evidence string `json:"evidence,omitempty"`
	At       int64  `json:"at,omitempty"`
	Local    string `json:"local,omitempty"`
}

// SearchRequest is a federated search.
type SearchRequest struct {
	MachineID string `json:"-"`
	Query     string `json:"query"`
	// About is the node that orders the places: case:<id>, sphere:<id>, a bare case id or a title.
	About string `json:"about,omitempty"`
	// Need names what the search must find, in words: «дата экзамена», «время вылета». The answer says which are filled.
	Need  []string `json:"need,omitempty"`
	Scope string   `json:"scope,omitempty"`
	// SearchedHashes are the searchedId of this run's earlier searches: the same one again is answered from memory.
	SearchedHashes []string `json:"searchedHashes,omitempty"`
	RunID          string   `json:"runId,omitempty"`
	Since          int64    `json:"since,omitempty"`
	Until          int64    `json:"until,omitempty"`
}

// SearchResponse is its answer in the common envelope.
type SearchResponse struct {
	NextReads    []ReadOption          `json:"nextReads,omitempty"`
	StopReason   string                `json:"stopReason,omitempty"`
	Partial      bool                  `json:"partial,omitempty"`
	OK           bool                  `json:"ok"`
	Hits         []SearchHit           `json:"hits"`
	Neighbors    []Neighbor            `json:"neighbors"`
	Satisfied    map[string]SearchSlot `json:"satisfied"`
	Missing      []string              `json:"missing"`
	ExpectedNew  int                   `json:"expectedNew"`
	SearchedID   string                `json:"searchedId"`
	Searched     []SearchedPlace       `json:"searched"`
	Stop         bool                  `json:"stop"`
	CachedSameAs string                `json:"cachedSameAs,omitempty"`
	Exhausted    bool                  `json:"exhausted"`
	Hint         string                `json:"hint"`
}

// searchedID is the stable id of a search: the same stems, about and scope give the same id whatever the word order.
func searchedID(userID, query, about, scope string, need []string) string {
	terms := recallTerms(query)
	sort.Strings(terms)
	ns := append([]string(nil), need...)
	for i := range ns {
		ns[i] = strings.ToLower(strings.TrimSpace(ns[i]))
	}
	sort.Strings(ns)
	h := sha256.Sum256([]byte(userID + "\x00" + strings.Join(terms, " ") + "\x00" + strings.TrimSpace(about) + "\x00" + scope + "\x00" + strings.Join(ns, "|")))
	return "sr_" + hex.EncodeToString(h[:8])
}

// The words of a need that ask for a time, and the words that say nothing of the subject.
var (
	needTimeWords = map[string]bool{"дата": true, "датой": true, "даты": true, "время": true, "когда": true, "срок": true, "сроки": true,
		"дедлайн": true, "at": true, "date": true, "time": true, "when": true, "deadline": true, "вылет": true, "начало": true, "конец": true}
	timeInText = regexp.MustCompile(`\b\d{1,2}[:.]\d{2}\b|\b\d{1,2}[./]\d{1,2}([./]\d{2,4})?\b|\b\d{1,2}\s+(янв|фев|мар|апр|мая|май|июн|июл|авг|сен|окт|ноя|дек)`)
)

// needFilled says whether a hit fills a need: it shares a stem of the need's subject words and, when the need asks for
// a time, carries one (a dated mark, or a date or time in its text).
func needFilled(need string, h SearchHit) bool {
	if h.Candidate || h.Ref == "" || h.Evidence == "" {
		return false
	}
	words := strings.FieldsFunc(strings.ToLower(need), func(r rune) bool { return r == '_' || r == ' ' || r == '-' || r == ',' })
	wantsTime := false
	var subject []string
	for _, w := range words {
		if needTimeWords[w] {
			wantsTime = true
			continue
		}
		subject = append(subject, w)
	}
	text := h.Title + " " + h.Snippet
	if len(subject) > 0 {
		if sc, _ := recallScore(recallTerms(strings.Join(subject, " ")), text); sc == 0 {
			return false
		}
	}
	if wantsTime {
		return h.At > 0 || timeInText.MatchString(strings.ToLower(text))
	}
	return len(subject) > 0
}

// FederatedSearch searches the hub's memory and then the places of the person in the order of experience: first the
// places linked to `about` (its case and spheres), widening only when the needs are not filled (scope auto), or every
// place at once (scope wide). Every place asked is told in Searched; with a runId each read is registered as
// evidence and its outcome teaches the place's prior.
func (s *Service) FederatedSearch(ctx context.Context, userID string, req SearchRequest) (SearchResponse, error) {
	req.Query = strings.TrimSpace(req.Query)
	if req.Scope == "" {
		req.Scope = ScopeAuto
	}
	if req.Scope != ScopeKnown && req.Scope != ScopeAuto && req.Scope != ScopeWide {
		return SearchResponse{}, httpx.Invalid("scope", "scope: known, auto или wide")
	}
	if req.Query == "" && len(req.Need) == 0 {
		return SearchResponse{}, httpx.Invalid("query", "Нужен query или need: что именно ищешь")
	}
	if req.Query == "" {
		req.Query = strings.Join(req.Need, " ")
	}
	resp := SearchResponse{OK: true, Hits: []SearchHit{}, Neighbors: []Neighbor{}, Satisfied: map[string]SearchSlot{}, Missing: []string{}, Searched: []SearchedPlace{}}
	resp.SearchedID = searchedID(userID, req.Query, req.About, req.Scope, req.Need)
	for _, h := range req.SearchedHashes {
		if h == resp.SearchedID {
			resp.CachedSameAs, resp.Stop, resp.Exhausted = h, true, true
			resp.StopReason = "no_new_source"
			resp.Missing = append(resp.Missing, req.Need...)
			resp.Hint = "Этот же поиск уже был в этом разборе: повтор ничего нового не даст и не списан. Вызывай report с тем, что есть; чего нет — так и напиши."
			return resp, nil
		}
	}
	aboutKind, aboutID := s.resolveAbout(ctx, userID, req.About)

	// 1. The hub's own memory: free and instant.
	rec, err := s.recallHub(ctx, userID, req.Query, aboutID, req.Until, req.Scope == ScopeKnown)
	if err != nil {
		return SearchResponse{}, err
	}
	place := SearchedPlace{Title: "хаб (дела, факты, метки)", Status: "empty"}
	for _, it := range rec.Items {
		if it.Kind == NodeSource {
			continue
		}
		evidence := it.Ref
		if it.ObjectKey {
			evidence = ""
		}
		resp.Hits = append(resp.Hits, SearchHit{Candidate: true, Ref: it.Ref, Source: "hub", Title: it.Title, Snippet: it.Snippet, At: it.At, EndAt: it.EndAt, Local: it.Local, CaseID: it.CaseID, Evidence: evidence})
		place.N++
	}
	if place.N > 0 {
		place.Status = "hit"
	}
	resp.Searched = append(resp.Searched, place)

	// 2. The places, in the order of experience.
	known := []Source{}
	if aboutKind == NodeSource {
		src, err := s.GetSource(ctx, userID, aboutID)
		if err != nil {
			return SearchResponse{}, err
		}
		known = append(known, src)
	} else if strings.HasPrefix(strings.TrimSpace(req.About), "source:") {
		return SearchResponse{}, httpx.Invalid("about", "Источник не найден")
	}
	if aboutID != "" && (aboutKind == NodeCase || aboutKind == NodeSphere) {
		if nc, err := s.InspectNodeContext(ctx, userID, NodeCase, aboutID); err == nil {
			for _, r := range nc.WhereToLook {
				known = append(known, r.Source)
			}
		}
	}
	all, err := s.ListSources(ctx, userID, 200)
	if err != nil {
		return SearchResponse{}, err
	}
	isKnown := map[string]bool{}
	for _, k := range known {
		isKnown[k.ID] = true
	}
	var wider []Source
	for _, src := range all {
		if !isKnown[src.ID] {
			wider = append(wider, src)
		}
	}
	searcher := s.sourceSearcher
	native := searcher == nil
	why := ""
	if native && (len(known) > 0 || len(wider) > 0) {
		searcher, why = s.telegramSearcher(ctx, userID)
	}
	skipReason := func(src Source) string {
		if src.Sensitive {
			return "Автоматическое чтение чувствительного источника отключено"
		}
		if native && telegramSourceChat(src) == "" {
			return "Нет адаптера источника, проверь доступные чтения через harnessly connectors"
		}
		return why
	}
	readCtx, cancel := context.WithTimeout(ctx, telegramSearchBudget)
	defer cancel()
	if native {
		observed := s.discoverEvents(readCtx, userID, req, all, known, &resp)
		resp.NextReads = rankReads(req, append(resp.NextReads, s.possibleReads(readCtx, userID, req, observed, known, all)...))
	}
	reads := 0
	ask := func(srcs []Source) {
		for _, src := range srcs {
			if reads >= searchPlacesMax || readCtx.Err() != nil || len(resp.Searched) > searchPlacesMax*2 {
				break
			}
			sp := SearchedPlace{SourceID: src.ID, Title: src.Title}
			if chat := telegramSourceChat(src); chat != "" {
				sp.Read = "harnessly connector read <id> search chat=" + chat + " q=<query>"
			}
			if reason := skipReason(src); reason != "" {
				sp.Status, sp.Why = "skipped", reason
				resp.Searched = append(resp.Searched, sp)
				continue
			}
			reads++
			hits, err := searcher(readCtx, userID, src, req.Query, req.Since, req.Until)
			switch {
			case err != nil && strings.Contains(strings.ToLower(err.Error()), "signin"):
				sp.Status, sp.Why = "signin", "нужен вход: место недоступно, повтор не поможет"
			case err != nil:
				sp.Status, sp.Why = "error", clip(err.Error(), 160)
			case len(hits) == 0:
				sp.Status = "empty"
			default:
				sp.Status, sp.N = "hit", len(hits)
			}
			if err != nil {
				hits = nil
			}
			caseID := aboutID
			if aboutKind == NodeSource {
				caseID = ""
			}
			evidence := s.registerSearchRead(ctx, userID, req.RunID, caseID, src, sp, hits)
			for _, h := range hits {
				h.SourceID, h.Source = src.ID, src.Title
				if h.Evidence == "" {
					h.Evidence = evidence
				}
				if h.Local == "" && h.At > 0 {
					h.Local = localSpan(h.At, h.EndAt, mskLocation())
				}
				resp.Hits = append(resp.Hits, h)
			}
			resp.Searched = append(resp.Searched, sp)
		}
	}
	fill := func() {
		resp.Missing = resp.Missing[:0]
		for _, n := range req.Need {
			if _, ok := resp.Satisfied[n]; ok {
				continue
			}
			found := false
			for _, h := range resp.Hits {
				if needFilled(n, h) {
					resp.Satisfied[n] = SearchSlot{Value: clip(h.Title, 200), Ref: h.Ref, Evidence: h.Evidence, At: h.At, Local: h.Local}
					found = true
					break
				}
			}
			if !found {
				resp.Missing = append(resp.Missing, n)
			}
		}
	}
	enough := func() bool {
		if len(req.Need) > 0 {
			return len(resp.Missing) == 0
		}
		places := map[string]bool{}
		for _, h := range resp.Hits {
			if h.SourceID != "" {
				places[h.SourceID] = true
			}
		}
		return len(places) > 0 && (len(resp.Hits) >= searchEnoughHits || len(places) >= 2)
	}
	fill()
	switch req.Scope {
	case ScopeWide:
		ask(append(append([]Source{}, known...), wider...))
		fill()
	default:
		if !enough() {
			ask(known)
			fill()
		}
		if req.Scope == ScopeAuto && !enough() {
			ask(wider)
			fill()
		}
	}
	// Do not truncate all primary reads behind the first ten hub matches.
	rank := func(h SearchHit) int {
		if h.SourceID != "" {
			return 3
		}
		if h.Source == "journal" {
			return 2
		}
		return 1
	}
	sort.SliceStable(resp.Hits, func(i, j int) bool { return rank(resp.Hits[i]) > rank(resp.Hits[j]) })
	if len(resp.Hits) > searchHitsMax {
		resp.Hits = resp.Hits[:searchHitsMax]
	}
	asked := map[string]bool{}
	for _, p := range resp.Searched {
		asked[p.SourceID] = true
	}
	for _, src := range all {
		if !asked[src.ID] && searcher != nil && skipReason(src) == "" {
			resp.ExpectedNew++
		}
	}
	resp.Neighbors = s.searchNeighbors(ctx, userID, resp.Hits)
	limited := readCtx.Err() != nil || (reads >= searchPlacesMax && resp.ExpectedNew > 0) || len(resp.Searched) > searchPlacesMax*2
	if enough() || limited {
		resp.NextReads = nil
	} else {
		// Count fresh destinations, not multiple tools of the same account.
		next := map[string]bool{}
		for _, read := range resp.NextReads {
			next[read.Connection] = true
		}
		resp.ExpectedNew += len(next)
	}
	resp.Stop = enough() || resp.ExpectedNew == 0 || limited
	lacking := len(resp.Hits) == 0 || len(resp.Missing) > 0
	resp.Partial = limited || skippedPlaces(resp.Searched) > 0
	for _, p := range resp.Searched {
		if p.Coverage == "journal" {
			resp.Partial = true
		}
	}
	switch {
	case len(req.Need) > 0 && len(resp.Missing) == 0:
		resp.StopReason = "answered"
	case limited:
		resp.StopReason = "budget"
	case !resp.Stop && len(resp.NextReads) > 0:
		resp.StopReason = "more_sources"
	case skippedPlaces(resp.Searched) > 0:
		resp.StopReason = "unavailable"
	case resp.Stop:
		resp.StopReason = "no_new_source"
	default:
		resp.StopReason = "more_sources"
	}
	switch {
	case len(req.Need) > 0 && len(resp.Missing) == 0:
		resp.Hint = "Всё из need найдено (satisfied, с evidence для цитаты). Дальше искать не нужно: вызывай note или report."
	case len(resp.NextReads) > 0 && !resp.Stop:
		resp.Hint = "Охват неполный. В nextReads есть варианты проверки, а не подтверждения. Выбери релевантное чтение с учётом уже проверенных источников. Для via=connector используй harnessly connector read, для via=mcp — tool_schema и разрешённый вызов. Права и аргументы проверяются отдельно. Не повторяй тот же запрос."
	case resp.Partial:
		resp.Hint = "Охват неполный. Проверь searched и нужный первоисточник отдельно. Совпадение или пропуск не подтверждает факт."
	case len(resp.Hits) > 0 && native:
		resp.Hint = "Это кандидаты для проверки. Время сообщения не определяет дату события. Сверь исходное сообщение и последующие ответы."
	case lacking && resp.ExpectedNew == 0:
		resp.Exhausted = true
		resp.Hint = "Не найдено" + missingText(resp.Missing) + ", а новых мест для поиска нет (expectedNew=0). Не повторяй поиск другими словами: напиши в report, что искал (searchedId) и не нашёл."
	case resp.Stop:
		resp.Hint = "Найденного достаточно. Вызывай note или report; повторный поиск ничего не добавит."
	default:
		resp.Hint = "Не найдено" + missingText(resp.Missing) + ". Шире ещё " + strconv.Itoa(resp.ExpectedNew) + " мест: harnessly dot search с --scope wide (scope=wide) один раз, или report с тем, что есть."
	}
	return resp, nil
}

func missingText(missing []string) string {
	if len(missing) == 0 {
		return ""
	}
	return ": " + strings.Join(missing, ", ")
}

func skippedPlaces(ps []SearchedPlace) int {
	n := 0
	for _, p := range ps {
		if p.Status == "skipped" || p.Status == "error" || p.Status == "signin" || p.Status == "partial" {
			n++
		}
	}
	return n
}

// resolveAbout reads `about` as a node: case:<id>, sphere:<id>, source:<id>, a bare id of a case, or a case's title.
func (s *Service) resolveAbout(ctx context.Context, userID, about string) (string, string) {
	about = strings.TrimSpace(about)
	if about == "" {
		return "", ""
	}
	if k, id, ok := strings.Cut(about, ":"); ok && graphKinds[k] {
		id = strings.TrimSpace(id)
		if id == "" {
			return "", ""
		}
		switch k {
		case NodeCase, NodeSphere:
			var exists string
			if s.d.DB.QueryRow(ctx, `SELECT id FROM dot_watch_items WHERE user_id = ? AND id = ?`, userID, id).Scan(&exists) != nil {
				return "", ""
			}
		case NodeSource:
			var exists string
			if s.d.DB.QueryRow(ctx, `SELECT id FROM dot_sources WHERE user_id = ? AND id = ?`, userID, id).Scan(&exists) != nil {
				return "", ""
			}
		}
		return k, id
	}
	var id string
	if s.d.DB.QueryRow(ctx, `SELECT id FROM dot_watch_items WHERE user_id = ? AND id = ?`, userID, about).Scan(&id) == nil {
		return NodeCase, id
	}
	if m := s.sphereMembers(ctx, userID, about); m != nil {
		for cid := range m {
			var parent string
			if s.d.DB.QueryRow(ctx, `SELECT parent_id FROM dot_watch_items WHERE id = ? AND user_id = ?`, cid, userID).Scan(&parent) == nil && !m[parent] {
				return NodeCase, cid
			}
		}
	}
	return "", ""
}

// registerSearchRead keeps a read of a place as evidence of the run and teaches the place's prior once.
func (s *Service) registerSearchRead(ctx context.Context, userID, runID, caseID string, src Source, sp SearchedPlace, hits []SearchHit) string {
	if runID == "" || sp.Status == "skipped" {
		return ""
	}
	status := "ok"
	if sp.Status == "error" || sp.Status == "signin" {
		status = sp.Status
	}
	payload := ""
	if sp.Status == "hit" {
		var passages []string
		for _, h := range hits {
			passages = append(passages, firstNonEmpty(h.Snippet, h.Title))
		}
		data, _ := json.Marshal(hubproto.Witness(runID, passages...))
		payload = string(data)
	}
	ev, err := s.RecordRunEvidence(ctx, RunEvidence{PayloadJSON: payload, RunID: runID, UserID: userID, SourceKind: src.Kind, SourceURL: src.Locator,
		ToolName: "search_everywhere", Status: status, Summary: clip(sp.Title, 370) + ": " + sp.Status})
	if err != nil {
		return ""
	}
	if status == "ok" {
		_, _ = s.RecordSourceOutcome(ctx, userID, SourceOutcome{SourceID: src.ID, CaseID: caseID, RunID: runID, EvidenceRef: ev.ID, Hit: sp.Status == "hit"})
	}
	if sp.Status != "hit" {
		return ""
	}
	return ev.ID
}

// searchNeighbors gives the cases of the top hits and their spheres, so that the agent needs no separate walk.
func (s *Service) searchNeighbors(ctx context.Context, userID string, hits []SearchHit) []Neighbor {
	out := []Neighbor{}
	seen := map[string]bool{}
	for _, h := range hits {
		if h.CaseID == "" || seen[h.CaseID] || len(out) >= 3 {
			continue
		}
		seen[h.CaseID] = true
		var parent string
		_ = s.d.DB.QueryRow(ctx, `SELECT parent_id FROM dot_watch_items WHERE id = ? AND user_id = ?`, h.CaseID, userID).Scan(&parent)
		out = append(out, Neighbor{Rel: "found_in", Direction: "out", Kind: NodeCase, ID: h.CaseID, Title: s.nodeTitle(ctx, userID, NodeCase, h.CaseID), Weight: 1})
		for _, sp := range s.spheresOf(ctx, userID, h.CaseID, parent) {
			if !seen[sp.id] {
				seen[sp.id] = true
				out = append(out, Neighbor{Rel: RelPartOfSphere, Direction: "out", Kind: NodeSphere, ID: sp.id, Title: sp.title, Weight: 1})
			}
		}
	}
	return out
}

// ---- note: a write that stands on evidence ----

// NoteRequest writes a fact, a time mark or a link on a case or a sphere.
type NoteRequest struct {
	On          string `json:"on"`   // case:<id> | sphere:<id> | a bare case id
	Kind        string `json:"kind"` // fact | mark | link
	Text        string `json:"text,omitempty"`
	Subject     string `json:"subject,omitempty"`
	Quote       string `json:"quote,omitempty"`
	EvidenceRef string `json:"evidenceRef"`
	RunID       string `json:"runId,omitempty"`
	// A mark.
	MarkKind string `json:"markKind,omitempty"` // deadline | event | window | recurring
	Label    string `json:"label,omitempty"`
	At       int64  `json:"at,omitempty"`
	EndAt    int64  `json:"endAt,omitempty"`
	Stakes   string `json:"stakes,omitempty"` // low | normal | high
	// A link.
	Rel    string `json:"rel,omitempty"`
	ToKind string `json:"toKind,omitempty"`
	ToID   string `json:"toId,omitempty"`
	// MinMarginMin is the room under which a collision is told (DefaultMinMarginMin when 0).
	MinMarginMin int `json:"minMarginMin,omitempty"`
}

// NoteResult is what was written and what it collides with.
type NoteResult struct {
	OK         bool                  `json:"ok"`
	ID         string                `json:"id"`
	Kind       string                `json:"kind"`
	Collisions []TimeMarginCollision `json:"collisions"`
	MarginMin  *int                  `json:"marginMin,omitempty"`
	Hint       string                `json:"hint"`
}

// evidenceKnown says whether a reference is something the hub can stand on: a registered read of a run, an event of
// the bus, an event of a case, or a hub object a recall gave (fact:, mark:, case:).
func (s *Service) evidenceKnown(ctx context.Context, userID, ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return false
	}
	var n int
	if k, id, ok := strings.Cut(ref, ":"); ok {
		switch k {
		case NodeFact:
			_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_case_facts WHERE id = ? AND user_id = ?`, id, userID).Scan(&n)
			return n > 0
		case NodeMark:
			_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_case_marks WHERE id = ? AND user_id = ?`, id, userID).Scan(&n)
			return n > 0
		case NodeCase:
			_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_watch_items WHERE id = ? AND user_id = ?`, id, userID).Scan(&n)
			return n > 0
		}
	}
	var name, status, payload string
	if s.d.DB.QueryRow(ctx, `SELECT tool_name,status,payload_json FROM dot_run_evidence WHERE id=? AND user_id=?`, ref, userID).Scan(&name, &status, &payload) == nil {
		if status != "ok" {
			return false
		}
		if name == "event_search" || name == "search_everywhere" || name == "chat_search" || strings.HasPrefix(name, "connector.") {
			var w hubproto.ReadWitness
			return json.Unmarshal([]byte(payload), &w) == nil && w.Hit
		}
		return true
	}
	_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM bus_events WHERE id = ? AND owner_id = ?`, ref, userID).Scan(&n)
	if n > 0 {
		return true
	}
	_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_case_events WHERE event_ref = ? AND user_id = ?`, ref, userID).Scan(&n)
	return n > 0
}

// NoteWithEvidence writes a fact, a mark or a link on a case, only with an evidence the hub knows, and answers at once
// with the collisions of a dated mark against the person's other cases and the smallest room in minutes.
func (s *Service) NoteWithEvidence(ctx context.Context, userID string, req NoteRequest) (NoteResult, error) {
	if !s.evidenceKnown(ctx, userID, req.EvidenceRef) {
		return NoteResult{}, httpx.New(http.StatusBadRequest, "evidence_unknown",
			"Запись только с evidenceRef, который хаб знает: evidence из ответа search_everywhere, ref из recall (fact:/mark:/case:) или id события. Сначала найди источник.")
	}
	kind, caseID := s.resolveAbout(ctx, userID, req.On)
	if caseID == "" || (kind != NodeCase && kind != NodeSphere) {
		return NoteResult{}, httpx.New(http.StatusNotFound, "node_not_found", "Нет такого дела или сферы: "+req.On+". Найди его через recall.")
	}
	out := NoteResult{OK: true, Kind: req.Kind, Collisions: []TimeMarginCollision{}}
	switch req.Kind {
	case "fact":
		if strings.TrimSpace(req.Text) == "" {
			return NoteResult{}, httpx.Invalid("text", "Факт без текста не нужен")
		}
		id, err := s.AddCaseFact(ctx, userID, caseID, CaseFact{Kind: "fact", Subject: req.Subject, Text: req.Text, Quote: req.Quote,
			SourceKind: "agent", SourceRef: req.EvidenceRef, Confidence: 0.8, CreatedBy: "agent"}, req.RunID)
		if err != nil {
			return NoteResult{}, caseErr(err)
		}
		out.ID = id
		out.Hint = "Факт записан."
	case "mark":
		if req.At <= 0 {
			return NoteResult{}, httpx.Invalid("at", "Метке нужно время at (Unix мс); размытое «в январе» — markKind=window с at и endAt")
		}
		mk := req.MarkKind
		if mk == "" {
			mk = MarkEvent
		}
		label := req.Label
		if label == "" {
			label = clip(req.Text, 120)
		}
		m, _, err := s.UpsertMark(ctx, userID, caseID, CaseMark{Kind: mk, Label: label, At: req.At, EndAt: req.EndAt, Stakes: req.Stakes,
			SourceKind: "agent", SourceRef: req.EvidenceRef, Confidence: 0.8, CreatedBy: "agent"}, clip(req.Quote, 300), req.RunID)
		if err != nil {
			return NoteResult{}, caseErr(err)
		}
		out.ID = m.ID
		cs, err := s.ComputeMarkCollisions(ctx, userID, caseID, req.At, req.EndAt, req.MinMarginMin)
		if err != nil {
			return NoteResult{}, err
		}
		out.Collisions, out.MarginMin = cs, minMargin(cs)
		if len(cs) > 0 {
			out.Hint = "Метка пересекается с другими планами (collisions, marginMin уже посчитан хабом в минутах). Это повод сказать человеку."
		} else {
			out.Hint = "Метка записана, пересечений с другими делами нет."
		}
	case "link":
		e, err := s.LinkEdge(ctx, userID, Edge{FromKind: kind, FromID: caseID, Rel: req.Rel, ToKind: req.ToKind, ToID: req.ToID, EvidenceRef: req.EvidenceRef})
		if err != nil {
			return NoteResult{}, err
		}
		out.ID = e.ID
		out.Hint = "Связь записана: в следующий раз это место будет в whereToLook."
	default:
		return NoteResult{}, httpx.Invalid("kind", "kind: fact, mark или link")
	}
	return out, nil
}

// ---- HTTP ----

func (s *Service) mountGraph(mux *http.ServeMux) {
	mux.Handle("GET /api/dot/sources", s.d.Require(s.withGate(s.handleListGraphSources)))
	mux.Handle("POST /api/dot/sources", s.d.Require(s.withGate(s.handleUpsertGraphSource)))
	mux.Handle("POST /api/dot/graph/recall", s.d.Require(s.withGate(s.handleGraphRecall)))
	mux.Handle("GET /api/dot/graph/context", s.d.Require(s.withGate(s.handleGraphContext)))
	mux.Handle("POST /api/dot/graph/search", s.d.Require(s.withGate(s.handleGraphSearch)))
	mux.Handle("POST /api/dot/graph/note", s.d.Require(s.withGate(s.handleGraphNote)))
	mux.Handle("POST /api/dot/graph/link", s.d.Require(s.withGate(s.handleGraphLink)))
}

func (s *Service) handleListGraphSources(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var (
		out any
		err error
	)
	if r.URL.Query().Get("for") == "filter" {
		out, err = s.ListSourcesForFilter(r.Context(), p.User.ID)
	} else {
		out, err = s.ListSources(r.Context(), p.User.ID, 200)
	}
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"sources": out})
	return nil
}

// handleUpsertGraphSource registers a place. Only the person in the browser names a place as their own (origin user)
// or marks it sensitive; an agent's token registers learned places.
func (s *Service) handleUpsertGraphSource(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in SourceInput
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if p.Token != nil {
		in.Origin, in.Sensitive = SourceOriginLearned, nil
	}
	src, err := s.UpsertSource(r.Context(), p.User.ID, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"source": src})
	return nil
}

func (s *Service) handleGraphRecall(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		Query  string `json:"query"`
		Sphere string `json:"sphere"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	res, err := s.RecallHub(r.Context(), p.User.ID, in.Query, in.Sphere)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, res)
	return nil
}

func (s *Service) handleGraphContext(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	q := r.URL.Query()
	res, err := s.InspectNodeContext(r.Context(), p.User.ID, q.Get("kind"), q.Get("id"))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, res)
	return nil
}

func (s *Service) handleGraphSearch(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in SearchRequest
	if err := readJSON(r, &in); err != nil {
		return err
	}
	// Only a machine-authenticated worker can attribute a read to a run.
	in.RunID = ""
	res, err := s.FederatedSearch(r.Context(), p.User.ID, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, res)
	return nil
}

func (s *Service) handleGraphNote(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in NoteRequest
	if err := readJSON(r, &in); err != nil {
		return err
	}
	res, err := s.NoteWithEvidence(r.Context(), p.User.ID, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, res)
	return nil
}

// handleGraphLink makes a link, or closes one with {"close": "<edge id>", "why": "..."}.
func (s *Service) handleGraphLink(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		Edge
		Close string `json:"close"`
		Why   string `json:"why"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if in.Close != "" {
		if err := s.CloseEdge(r.Context(), p.User.ID, in.Close, in.Why); err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "closed": in.Close})
		return nil
	}
	if strings.TrimSpace(in.EvidenceRef) == "" {
		return httpx.New(http.StatusBadRequest, "evidence_required", "Связь только с evidenceRef: что показало, что они связаны")
	}
	if !s.evidenceKnown(r.Context(), p.User.ID, in.EvidenceRef) {
		return httpx.New(http.StatusBadRequest, "evidence_unknown", "Неизвестный evidenceRef: передай id события, факта, метки или чтения")
	}
	e, err := s.LinkEdge(r.Context(), p.User.ID, in.Edge)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "edge": e})
	return nil
}
