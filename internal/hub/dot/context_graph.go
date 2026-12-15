package dot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"sort"
	"strings"
	"unicode"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// The context graph of Metis vNext: one registry of the places where the person's information lives (dot_sources) and
// one table of links between their cases, spheres, places, people and keys (dot_edges). Nodes are made by code (a place
// is a connection's locator, a person an account id); the agent writes only links and notes that stand on evidence.
// What a read gave is learned from dot_run_evidence: a hit raises the place's Beta prior, a miss lowers it a little,
// and a critical find raises its tail risk, which misses never lower.

// Node kinds of the graph.
const (
	NodeCase   = "case"
	NodeSphere = "sphere" // a case of lifecycle ongoing: study, work, family
	NodeSource = "source"
	NodePerson = "person"
	NodeKey    = "key"
	NodeEvent  = "event"
	NodeMark   = "mark"
	NodeFact   = "fact"
)

// Relations of the graph: a closed list, a new one only by a migration.
const (
	RelAboutSource      = "about_source"      // case|sphere → source: the case is discussed or answered there
	RelInvolvesPerson   = "involves_person"   // case|sphere → person
	RelPartOfSphere     = "part_of_sphere"    // case|source → sphere
	RelBlocksOrDepends  = "blocks_or_depends" // case → case
	RelConflictsWith    = "conflicts_with"    // case|mark → case|mark
	RelSupersedes       = "supersedes"        // fact|mark|case → the same kind
	RelSameAs           = "same_as"           // source → source, person → person
	RelKeyOfCase        = "key_of_case"       // key → case (dot_case_keys stays beside it for the shadow period)
	SourceOriginUser    = "user"
	SourceOriginLearned = "learned"
)

var graphRels = map[string]bool{RelAboutSource: true, RelInvolvesPerson: true, RelPartOfSphere: true, RelBlocksOrDepends: true,
	RelConflictsWith: true, RelSupersedes: true, RelSameAs: true, RelKeyOfCase: true}

var graphKinds = map[string]bool{NodeCase: true, NodeSphere: true, NodeSource: true, NodePerson: true, NodeKey: true,
	NodeEvent: true, NodeMark: true, NodeFact: true}

// Guards against edge explosion: a link of a person is made to a case or a sphere only (never to a place, where a
// channel of 500 members would make 500 links), and a node holds at most so many open links of one relation.
const (
	maxOpenEdgesPerRel    = 200
	maxPersonEdgesPerNode = 60
	sourceUseHalfLifeDays = 120.0 // alpha/beta drift back to the neutral prior without new reads
	tailRiskHalfLifeDays  = 365.0
)

// ErrEdgeCap is returned when a node already holds as many open links of a relation as it may.
var ErrEdgeCap = errors.New("edge cap")

// Source is one place in the registry.
type Source struct {
	ID            string  `json:"id"`
	Kind          string  `json:"kind"`
	Locator       string  `json:"locator"`
	Title         string  `json:"title"`
	WhatLivesHere string  `json:"whatLivesHere,omitempty"`
	Alpha         float64 `json:"alpha"`
	Beta          float64 `json:"beta"`
	TailRisk      float64 `json:"tailRisk"`
	Hits          int     `json:"hits"`
	LastHitAt     int64   `json:"lastHitAt,omitempty"`
	Origin        string  `json:"origin"`
	Sensitive     bool    `json:"sensitive,omitempty"`
	CreatedAt     int64   `json:"createdAt"`
	UpdatedAt     int64   `json:"updatedAt"`
	// Use is the decayed mean of the Beta prior: how likely a read here helps now.
	Use float64 `json:"use"`
}

// SourceID is the stable id of a place of a person: the same locator always gives the same id.
func SourceID(userID, kind, locator string) string {
	h := sha256.Sum256([]byte(userID + "\x00" + strings.ToLower(strings.TrimSpace(kind)) + "\x00" + strings.TrimSpace(locator)))
	return "src_" + hex.EncodeToString(h[:10])
}

const sourceColumns = `id, kind, locator, title, what_lives_here, alpha, beta, tail_risk, hits, last_hit_at, origin, sensitive, created_at, updated_at`

func (s *Service) scanSource(row interface{ Scan(...any) error }) (Source, error) {
	var src Source
	var sens int
	if err := row.Scan(&src.ID, &src.Kind, &src.Locator, &src.Title, &src.WhatLivesHere, &src.Alpha, &src.Beta, &src.TailRisk,
		&src.Hits, &src.LastHitAt, &src.Origin, &sens, &src.CreatedAt, &src.UpdatedAt); err != nil {
		return Source{}, err
	}
	src.Sensitive = sens == 1
	src.Use, src.TailRisk = s.decayedUse(src)
	return src, nil
}

// decayedUse is the mean of the Beta prior pulled back towards 1/2 by the time since the last update, and the tail
// risk halved every tailRiskHalfLifeDays: a place where nothing was found for half a year is neutral again, not dead.
func (s *Service) decayedUse(src Source) (float64, float64) {
	days := float64(store.Ms(s.d.Now())-src.UpdatedAt) / 86400000
	if days < 0 {
		days = 0
	}
	k := math.Pow(0.5, days/sourceUseHalfLifeDays)
	a := 1 + (src.Alpha-1)*k
	b := 1 + (src.Beta-1)*k
	tail := src.TailRisk * math.Pow(0.5, days/tailRiskHalfLifeDays)
	return a / (a + b), tail
}

// SourceInput is what UpsertSource takes.
type SourceInput struct {
	Kind          string `json:"kind"`
	Locator       string `json:"locator"`
	Title         string `json:"title,omitempty"`
	WhatLivesHere string `json:"whatLivesHere,omitempty"`
	Origin        string `json:"origin,omitempty"`    // user | learned
	Sensitive     *bool  `json:"sensitive,omitempty"` // only the person sets it
}

// UpsertSource registers a place (or refreshes its title and description) and gives it. A place the person named keeps
// origin user: a later learned upsert never lowers it.
func (s *Service) UpsertSource(ctx context.Context, userID string, in SourceInput) (Source, error) {
	in.Kind = clip(strings.ToLower(strings.TrimSpace(in.Kind)), 40)
	in.Locator = clip(strings.TrimSpace(in.Locator), 500)
	if in.Kind == "" || in.Locator == "" {
		return Source{}, httpx.Invalid("locator", "Нужны kind и locator места, например kind=channel locator=tg:-1001234")
	}
	if in.Origin != SourceOriginUser {
		in.Origin = SourceOriginLearned
	}
	id := SourceID(userID, in.Kind, in.Locator)
	now := store.Ms(s.d.Now())
	sens := 0
	if in.Sensitive != nil && *in.Sensitive {
		sens = 1
	}
	_, err := s.d.DB.Exec(ctx, `INSERT INTO dot_sources (id, user_id, kind, locator, title, what_lives_here, origin, sensitive, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET
			title = CASE WHEN excluded.title <> '' THEN excluded.title ELSE dot_sources.title END,
			what_lives_here = CASE WHEN excluded.what_lives_here <> '' THEN excluded.what_lives_here ELSE dot_sources.what_lives_here END,
			origin = CASE WHEN excluded.origin = 'user' THEN 'user' ELSE dot_sources.origin END`,
		id, userID, clip(in.Kind, 40), clip(in.Locator, 500), clip(in.Title, 200), clip(in.WhatLivesHere, 600), in.Origin, sens, now, now)
	if err != nil {
		return Source{}, err
	}
	if in.Sensitive != nil {
		if _, err := s.d.DB.Exec(ctx, `UPDATE dot_sources SET sensitive = ? WHERE id = ? AND user_id = ?`, sens, id, userID); err != nil {
			return Source{}, err
		}
	}
	return s.GetSource(ctx, userID, id)
}

// GetSource reads one place of the person.
func (s *Service) GetSource(ctx context.Context, userID, id string) (Source, error) {
	src, err := s.scanSource(s.d.DB.QueryRow(ctx, `SELECT `+sourceColumns+` FROM dot_sources WHERE id = ? AND user_id = ?`, id, userID))
	if err != nil {
		return Source{}, httpx.New(404, "source_not_found", "Нет такого места: "+id)
	}
	return src, nil
}

// ListSources gives the person's places, the most useful first.
func (s *Service) ListSources(ctx context.Context, userID string, limit int) ([]Source, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.d.DB.Query(ctx, `SELECT `+sourceColumns+` FROM dot_sources WHERE user_id = ? ORDER BY updated_at DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Source
	for rows.Next() {
		src, err := s.scanSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, src)
	}
	sortSources(out)
	return out, rows.Err()
}

// sortSources ranks places: the person's own first, then by tail risk, then by use.
func sortSources(xs []Source) {
	sort.SliceStable(xs, func(i, j int) bool {
		if (xs[i].Origin == SourceOriginUser) != (xs[j].Origin == SourceOriginUser) {
			return xs[i].Origin == SourceOriginUser
		}
		if math.Abs(xs[i].TailRisk-xs[j].TailRisk) > 0.05 {
			return xs[i].TailRisk > xs[j].TailRisk
		}
		return xs[i].Use > xs[j].Use
	})
}

// SourceOutcome is what one read of a place gave.
type SourceOutcome struct {
	SourceID    string `json:"sourceId"`
	CaseID      string `json:"caseId,omitempty"`
	RunID       string `json:"runId,omitempty"`
	EvidenceRef string `json:"evidenceRef"` // the read: a dot_run_evidence id or the event or document that was read
	Hit         bool   `json:"hit"`
	Cited       bool   `json:"cited,omitempty"`
	Critical    bool   `json:"critical,omitempty"` // what it gave has high stakes (an exam, an expulsion, a flight)
}

// RecordSourceOutcome learns from one read. A read is counted once: the same evidence for the same place never pumps
// the weight again (a run that rereads its own find, or a replay, changes nothing) — that is the guard against a place
// poisoning itself by its own citations. A hit raises alpha (a cited one more), a miss raises beta a little, a critical
// hit raises the tail risk, which misses never lower. With a case, a hit also strengthens the link case → place.
// counted says whether this call changed the weights.
func (s *Service) RecordSourceOutcome(ctx context.Context, userID string, o SourceOutcome) (counted bool, err error) {
	if strings.TrimSpace(o.SourceID) == "" || strings.TrimSpace(o.EvidenceRef) == "" {
		return false, httpx.Invalid("evidenceRef", "Нужны sourceId и evidenceRef: исход чтения считается только по конкретному доказательству")
	}
	if _, err := s.GetSource(ctx, userID, o.SourceID); err != nil {
		return false, err
	}
	now := store.Ms(s.d.Now())
	hit, cited := boolInt(o.Hit), boolInt(o.Cited)
	err = s.d.DB.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		// The evidence row the run already has: mark it once.
		res, err := q.Exec(ctx, `UPDATE dot_run_evidence SET source_id = ?, case_id = ?, hit = ?, cited = ?
			WHERE id = ? AND user_id = ? AND hit IS NULL`, o.SourceID, o.CaseID, hit, cited, o.EvidenceRef, userID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			var exists int
			_ = q.QueryRow(ctx, `SELECT COUNT(*) FROM dot_run_evidence WHERE id = ? AND user_id = ?`, o.EvidenceRef, userID).Scan(&exists)
			if exists > 0 {
				return nil // counted before
			}
			// A read the run did not register: a synthetic row keyed by (place, evidence), so a repeat collides.
			h := sha256.Sum256([]byte(userID + "\x00" + o.SourceID + "\x00" + o.EvidenceRef))
			id := "rv_" + hex.EncodeToString(h[:12])
			res, err = q.Exec(ctx, `INSERT INTO dot_run_evidence (id, run_id, user_id, source_kind, source_url, tool_name, status, summary, observed_at, source_id, case_id, hit, cited)
				VALUES (?, ?, ?, 'outcome', '', '', 'ok', ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
				id, o.RunID, userID, clip(o.EvidenceRef, 400), now, o.SourceID, o.CaseID, hit, cited)
			if err != nil {
				return err
			}
			if n, _ = res.RowsAffected(); n == 0 {
				return nil
			}
		}
		counted = true
		switch {
		case o.Hit && o.Cited:
			_, err = q.Exec(ctx, `UPDATE dot_sources SET alpha = alpha + 1, hits = hits + 1, last_hit_at = ?, updated_at = ? WHERE id = ? AND user_id = ?`, now, now, o.SourceID, userID)
		case o.Hit:
			_, err = q.Exec(ctx, `UPDATE dot_sources SET alpha = alpha + 0.5, hits = hits + 1, last_hit_at = ?, updated_at = ? WHERE id = ? AND user_id = ?`, now, now, o.SourceID, userID)
		default:
			_, err = q.Exec(ctx, `UPDATE dot_sources SET beta = beta + 0.3, updated_at = ? WHERE id = ? AND user_id = ?`, now, o.SourceID, userID)
		}
		if err != nil {
			return err
		}
		if o.Hit && o.Critical {
			if _, err := q.Exec(ctx, `UPDATE dot_sources SET tail_risk = CASE WHEN tail_risk + 0.5 > 1 THEN 1 ELSE tail_risk + 0.5 END WHERE id = ? AND user_id = ?`, o.SourceID, userID); err != nil {
				return err
			}
		}
		if o.CaseID != "" {
			if o.Hit {
				_, err = s.linkEdge(ctx, q, userID, Edge{FromKind: NodeCase, FromID: o.CaseID, Rel: RelAboutSource, ToKind: NodeSource, ToID: o.SourceID, EvidenceRef: o.EvidenceRef})
				if errors.Is(err, ErrEdgeCap) {
					err = nil
				}
				return err
			}
			_, err = q.Exec(ctx, `UPDATE dot_edges SET misses = misses + 1, updated_at = ? WHERE user_id = ? AND from_kind = ? AND from_id = ? AND rel = ? AND to_kind = ? AND to_id = ? AND closed_at = 0`,
				now, userID, NodeCase, o.CaseID, RelAboutSource, NodeSource, o.SourceID)
		}
		return err
	})
	return counted, err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// FilterSource is the safe projection of a place for the cheap filter's prompt: what the place is and what it gave,
// never a sensitive place or the title of a sensitive sphere.
type FilterSource struct {
	ID            string   `json:"id"`
	Kind          string   `json:"kind"`
	Locator       string   `json:"locator"`
	Title         string   `json:"title"`
	WhatLivesHere string   `json:"whatLivesHere,omitempty"`
	Use           float64  `json:"use"`
	TailRisk      float64  `json:"tailRisk"`
	Origin        string   `json:"origin"`
	Spheres       []string `json:"spheres,omitempty"`
}

// ListSourcesForFilter gives the places the cheap filter may know about, ranked like ListSources. Sensitive places are
// left out; spheres the person's profile marks sensitive are left out of Spheres, and a place that belongs only to
// sensitive spheres is left out whole.
func (s *Service) ListSourcesForFilter(ctx context.Context, userID string) ([]FilterSource, error) {
	srcs, err := s.ListSources(ctx, userID, 200)
	if err != nil {
		return nil, err
	}
	sensitive := map[string]bool{}
	if prof, err := s.GetUserProfile(ctx, userID); err == nil {
		for _, z := range prof.FocusZones {
			if z.Sensitive {
				sensitive[strings.ToLower(strings.TrimSpace(z.Name))] = true
			}
		}
	}
	spheres, err := s.sourceSpheres(ctx, userID)
	if err != nil {
		return nil, err
	}
	var out []FilterSource
	for _, src := range srcs {
		if src.Sensitive {
			continue
		}
		var names []string
		hidden := 0
		for _, name := range spheres[src.ID] {
			if sensitive[strings.ToLower(strings.TrimSpace(name))] {
				hidden++
				continue
			}
			names = append(names, name)
		}
		if hidden > 0 && len(names) == 0 {
			continue
		}
		// Never leak unverified learned sources (0 hits and unlinked to any sphere) to the external cheap filter.
		if src.Origin != SourceOriginUser && src.Hits == 0 && len(names) == 0 {
			continue
		}
		out = append(out, FilterSource{ID: src.ID, Kind: src.Kind, Locator: src.Locator, Title: src.Title, WhatLivesHere: src.WhatLivesHere,
			Use: math.Round(src.Use*100) / 100, TailRisk: math.Round(src.TailRisk*100) / 100, Origin: src.Origin, Spheres: names})
	}
	return out, nil
}

// sourceSpheres maps each place to the titles of the spheres it is linked to: directly (place → sphere) or through a
// case about it (case → place, case → sphere or the case's parent of lifecycle ongoing).
func (s *Service) sourceSpheres(ctx context.Context, userID string) (map[string][]string, error) {
	out := map[string][]string{}
	add := func(src, title string) {
		if title == "" {
			return
		}
		for _, t := range out[src] {
			if t == title {
				return
			}
		}
		out[src] = append(out[src], title)
	}
	rows, err := s.d.DB.Query(ctx, `SELECT e.from_id, w.title FROM dot_edges e JOIN dot_watch_items w ON w.id = e.to_id AND w.user_id = e.user_id
		WHERE e.user_id = ? AND e.from_kind = ? AND e.rel = ? AND e.closed_at = 0`, userID, NodeSource, RelPartOfSphere)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var src, title string
		if rows.Scan(&src, &title) == nil {
			add(src, title)
		}
	}
	rows.Close()
	rows, err = s.d.DB.Query(ctx, `SELECT e.to_id, w.id, w.title, w.parent_id, COALESCE(st.lifecycle, '') FROM dot_edges e
		JOIN dot_watch_items w ON w.id = e.from_id AND w.user_id = e.user_id LEFT JOIN dot_case_state st ON st.case_id = w.id
		WHERE e.user_id = ? AND e.from_kind IN (?, ?) AND e.rel = ? AND e.to_kind = ? AND e.closed_at = 0`,
		userID, NodeCase, NodeSphere, RelAboutSource, NodeSource)
	if err != nil {
		return nil, err
	}
	type link struct{ src, id, title, parent, life string }
	var links []link
	for rows.Next() {
		var l link
		if rows.Scan(&l.src, &l.id, &l.title, &l.parent, &l.life) == nil {
			links = append(links, l)
		}
	}
	rows.Close()
	for _, l := range links {
		if l.life == LifecycleOngoing {
			add(l.src, l.title)
			continue
		}
		for _, sp := range s.spheresOf(ctx, userID, l.id, l.parent) {
			add(l.src, sp.title)
		}
	}
	return out, nil
}

type nodeRef struct{ kind, id, title string }

// spheresOf are the spheres a case belongs to: its parent chain of lifecycle ongoing and its part_of_sphere links.
func (s *Service) spheresOf(ctx context.Context, userID, caseID, parentID string) []nodeRef {
	var out []nodeRef
	seen := map[string]bool{caseID: true}
	for p, depth := parentID, 0; p != "" && depth < 4 && !seen[p]; depth++ {
		seen[p] = true
		var title, next, life string
		if s.d.DB.QueryRow(ctx, `SELECT w.title, w.parent_id, COALESCE(st.lifecycle, '') FROM dot_watch_items w LEFT JOIN dot_case_state st ON st.case_id = w.id
			WHERE w.id = ? AND w.user_id = ?`, p, userID).Scan(&title, &next, &life) != nil {
			break
		}
		if life == LifecycleOngoing {
			out = append(out, nodeRef{NodeSphere, p, title})
		}
		p = next
	}
	rows, err := s.d.DB.Query(ctx, `SELECT e.to_id, w.title FROM dot_edges e JOIN dot_watch_items w ON w.id = e.to_id AND w.user_id = e.user_id
		WHERE e.user_id = ? AND e.from_kind IN (?, ?) AND e.from_id = ? AND e.rel = ? AND e.closed_at = 0`, userID, NodeCase, NodeSphere, caseID, RelPartOfSphere)
	if err == nil {
		for rows.Next() {
			var id, title string
			if rows.Scan(&id, &title) == nil && !seen[id] {
				seen[id] = true
				out = append(out, nodeRef{NodeSphere, id, title})
			}
		}
		rows.Close()
	}
	return out
}

// Edge is one link of the graph.
type Edge struct {
	ID          string  `json:"id"`
	FromKind    string  `json:"fromKind"`
	FromID      string  `json:"fromId"`
	Rel         string  `json:"rel"`
	ToKind      string  `json:"toKind"`
	ToID        string  `json:"toId"`
	Scope       string  `json:"scope,omitempty"`
	EvidenceRef string  `json:"evidenceRef,omitempty"`
	Weight      float64 `json:"weight"`
	Hits        int     `json:"hits"`
	Misses      int     `json:"misses"`
	ValidFrom   int64   `json:"validFrom,omitempty"`
	ValidTo     int64   `json:"validTo,omitempty"`
	KnownFrom   int64   `json:"knownFrom,omitempty"`
	KnownTo     int64   `json:"knownTo,omitempty"`
	ClosedAt    int64   `json:"closedAt,omitempty"`
	CreatedAt   int64   `json:"createdAt"`
	UpdatedAt   int64   `json:"updatedAt"`
}

const edgeColumns = `id, from_kind, from_id, rel, to_kind, to_id, scope, evidence_ref, weight, hits, misses, valid_from, valid_to, known_from, known_to, closed_at, created_at, updated_at`

func scanEdge(row interface{ Scan(...any) error }) (Edge, error) {
	var e Edge
	err := row.Scan(&e.ID, &e.FromKind, &e.FromID, &e.Rel, &e.ToKind, &e.ToID, &e.Scope, &e.EvidenceRef, &e.Weight, &e.Hits, &e.Misses,
		&e.ValidFrom, &e.ValidTo, &e.KnownFrom, &e.KnownTo, &e.ClosedAt, &e.CreatedAt, &e.UpdatedAt)
	return e, err
}

// LinkEdge makes a link or, when the same open link exists, strengthens it (hits + 1, weight + 1, capped at 10). It
// checks the relation and the kinds, refuses a person linked to a place (big groups would explode the graph) and a
// node over its cap of open links of the relation (ErrEdgeCap, as httpx 409 edge_cap).
func (s *Service) LinkEdge(ctx context.Context, userID string, e Edge) (Edge, error) {
	var out Edge
	err := s.d.DB.Tx(ctx, func(tx store.Store) error {
		var err error
		out, err = s.linkEdge(ctx, tx.Q(), userID, e)
		return err
	})
	if errors.Is(err, ErrEdgeCap) {
		return Edge{}, httpx.New(409, "edge_cap", "У узла уже слишком много открытых связей этого вида: закрой лишние (close) или свяжи с делом, а не с местом")
	}
	return out, err
}

func (s *Service) linkEdge(ctx context.Context, q store.Q, userID string, e Edge) (Edge, error) {
	e.Rel = strings.TrimSpace(e.Rel)
	if !graphRels[e.Rel] {
		return Edge{}, httpx.Invalid("rel", "Связь бывает только: about_source, involves_person, part_of_sphere, blocks_or_depends, conflicts_with, supersedes, same_as, key_of_case")
	}
	if !graphKinds[e.FromKind] || !graphKinds[e.ToKind] || strings.TrimSpace(e.FromID) == "" || strings.TrimSpace(e.ToID) == "" {
		return Edge{}, httpx.Invalid("node", "Узел — это case, sphere, source, person, key, event, mark или fact с непустым id")
	}
	if e.FromKind == e.ToKind && e.FromID == e.ToID {
		return Edge{}, httpx.Invalid("node", "Связь узла с самим собой не нужна")
	}
	if e.Rel == RelInvolvesPerson && (e.FromKind == NodeSource || e.ToKind == NodeSource) {
		return Edge{}, httpx.Invalid("rel", "Человека связывай с делом или сферой, а не с местом: в больших группах это тысячи лишних связей")
	}
	now := store.Ms(s.d.Now())
	cur, err := scanEdge(q.QueryRow(ctx, `SELECT `+edgeColumns+` FROM dot_edges WHERE user_id = ? AND from_kind = ? AND from_id = ? AND rel = ? AND to_kind = ? AND to_id = ? AND closed_at = 0`,
		userID, e.FromKind, e.FromID, e.Rel, e.ToKind, e.ToID))
	if err == nil {
		if _, err := q.Exec(ctx, `UPDATE dot_edges SET hits = hits + 1, weight = CASE WHEN weight + 1 > 10 THEN 10 ELSE weight + 1 END, updated_at = ?,
			evidence_ref = CASE WHEN ? <> '' THEN ? ELSE evidence_ref END WHERE id = ?`, now, e.EvidenceRef, clip(e.EvidenceRef, 300), cur.ID); err != nil {
			return Edge{}, err
		}
		return scanEdge(q.QueryRow(ctx, `SELECT `+edgeColumns+` FROM dot_edges WHERE id = ?`, cur.ID))
	}
	limit := maxOpenEdgesPerRel
	if e.Rel == RelInvolvesPerson {
		limit = maxPersonEdgesPerNode
	}
	var n int
	_ = q.QueryRow(ctx, `SELECT COUNT(*) FROM dot_edges WHERE user_id = ? AND from_kind = ? AND from_id = ? AND rel = ? AND closed_at = 0`,
		userID, e.FromKind, e.FromID, e.Rel).Scan(&n)
	if n >= limit {
		return Edge{}, ErrEdgeCap
	}
	if e.Weight <= 0 {
		e.Weight = 1
	}
	if e.ValidFrom == 0 {
		e.ValidFrom = now
	}
	e.ID = newID("edge")
	if _, err := q.Exec(ctx, `INSERT INTO dot_edges (id, user_id, from_kind, from_id, rel, to_kind, to_id, scope, evidence_ref, weight, hits, misses, valid_from, valid_to, known_from, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, 0, ?, ?, ?, ?, ?)`,
		e.ID, userID, e.FromKind, clip(e.FromID, 300), e.Rel, e.ToKind, clip(e.ToID, 300), clip(e.Scope, 120), clip(e.EvidenceRef, 300), math.Min(e.Weight, 10),
		e.ValidFrom, e.ValidTo, now, now, now); err != nil {
		return Edge{}, err
	}
	return scanEdge(q.QueryRow(ctx, `SELECT `+edgeColumns+` FROM dot_edges WHERE id = ?`, e.ID))
}

// CloseEdge closes an open link at once, whatever its weight: it no longer counts, the row stays for the history.
func (s *Service) CloseEdge(ctx context.Context, userID, edgeID, why string) error {
	now := store.Ms(s.d.Now())
	res, err := s.d.DB.Exec(ctx, `UPDATE dot_edges SET closed_at = ?, known_to = ?, valid_to = CASE WHEN valid_to = 0 THEN ? ELSE valid_to END,
		scope = CASE WHEN ? <> '' THEN ? ELSE scope END, updated_at = ? WHERE id = ? AND user_id = ? AND closed_at = 0`,
		now, now, now, why, clip("closed: "+why, 120), now, edgeID, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return httpx.New(404, "edge_not_found", "Нет такой открытой связи: "+edgeID)
	}
	return nil
}

// EdgesOf gives the open links of a node, both ways, the strongest first.
func (s *Service) EdgesOf(ctx context.Context, userID, kind, id string, limit int) ([]Edge, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	kinds := []string{kind}
	if kind == NodeCase || kind == NodeSphere {
		kinds = []string{NodeCase, NodeSphere}
	}
	rows, err := s.d.DB.Query(ctx, `SELECT `+edgeColumns+` FROM dot_edges WHERE user_id = ? AND closed_at = 0 AND
		((from_kind IN (?, ?) AND from_id = ?) OR (to_kind IN (?, ?) AND to_id = ?)) ORDER BY weight DESC, updated_at DESC LIMIT ?`,
		userID, kinds[0], kinds[len(kinds)-1], id, kinds[0], kinds[len(kinds)-1], id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Edge
	for rows.Next() {
		e, err := scanEdge(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ---- recall: the instant search over what the hub already holds ----

// RecallHit is one thing the hub found.
type RecallHit struct {
	ObjectKey bool     `json:"objectKey,omitempty"` // an exact case locator, not evidence of an outcome
	Ref       string   `json:"ref"`                 // case:<id> | fact:<id> | mark:<id> | source:<id>
	Kind      string   `json:"kind"`
	Title     string   `json:"title"`
	Snippet   string   `json:"snippet,omitempty"`
	CaseID    string   `json:"caseId,omitempty"`
	At        int64    `json:"at,omitempty"`
	EndAt     int64    `json:"endAt,omitempty"`
	Local     string   `json:"local,omitempty"`
	Stakes    string   `json:"stakes,omitempty"`
	Why       []string `json:"why,omitempty"`
	Score     float64  `json:"score"`
}

// RecallResult is the answer of RecallHub in the common envelope.
type RecallResult struct {
	OK        bool        `json:"ok"`
	Items     []RecallHit `json:"items"`
	Searched  []string    `json:"searched"`
	Exhausted bool        `json:"exhausted"`
	Hint      string      `json:"hint"`
}

// recallTerms are the stems of a query: words of three letters and longer, cut to six letters, ё as е; «экз» meets
// «экзамен» and «самолёт» meets «самолета».
func recallTerms(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(strings.ReplaceAll(text, "ё", "е")), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		r := []rune(w)
		if len(r) < 3 {
			continue
		}
		if len(r) > 6 {
			r = r[:6]
		}
		st := string(r)
		if !seen[st] {
			seen[st] = true
			out = append(out, st)
		}
	}
	return out
}

// recallScore is how many of the query's stems a text holds (a stem matches a word that starts with it), and which.
func recallScore(terms []string, text string) (float64, []string) {
	if len(terms) == 0 {
		return 0, nil
	}
	words := strings.FieldsFunc(strings.ToLower(strings.ReplaceAll(text, "ё", "е")), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	var score float64
	var why []string
	for _, t := range terms {
		for _, w := range words {
			if strings.HasPrefix(w, t) || (len([]rune(w)) >= 3 && strings.HasPrefix(t, w)) {
				score += float64(len([]rune(t)))
				why = append(why, "«"+t+"»")
				break
			}
		}
	}
	return score, why
}

const recallScan = 2000

// RecallHub finds what the hub already holds about a query, with no outside call: the person's cases (title and notes),
// current facts, live marks (with their local time) and places. sphere (an id or a title, optional) lifts what belongs
// to that sphere. An empty answer says where it looked and what to do next.
func (s *Service) RecallHub(ctx context.Context, userID, query, sphere string) (RecallResult, error) {
	return s.recallHub(ctx, userID, query, sphere, 0, false)
}

func (s *Service) recallHub(ctx context.Context, userID, query, sphere string, until int64, knownOnly bool) (RecallResult, error) {
	// A current note may describe the future of a replay. When no
	// historical revision is available, omit the changed row. The due
	// date of a mark may still be later than the question being asked.
	if until <= 0 {
		until = math.MaxInt64
	}
	terms := recallTerms(query)
	res := RecallResult{OK: true, Searched: []string{"cases", "facts", "marks", "sources"}}
	if len(terms) == 0 {
		res.Exhausted = true
		res.Hint = "В запросе нет слов от трёх букв: напиши, что ищешь (имя, название, дату), например «экзамен самолёт»."
		return res, nil
	}
	inSphere := s.sphereMembers(ctx, userID, sphere)
	loc := mskLocation()
	masks, err := memoryMasks(ctx, s.d.DB, userID, "")
	if err != nil {
		return res, err
	}
	var hits []RecallHit
	target := exactObjectLink(query)
	linked := map[string]bool{}
	if target.path != "" {
		cases, err := s.objectCaseHints(ctx, userID, target, until)
		if err != nil {
			return res, err
		}
		for _, c := range cases {
			if knownOnly && c.CaseID != sphere && !inSphere[c.CaseID] {
				continue
			}
			linked[c.CaseID] = true
			hits = append(hits, c)
		}
	}
	push := func(h RecallHit, text string) {
		if h.Kind == NodeCase && linked[h.CaseID] {
			return
		}
		if target.path != "" && knownOnly && h.CaseID != sphere && !inSphere[h.CaseID] {
			return
		}
		if target.path != "" && target.index(text) < 0 {
			return
		}
		sc, why := recallScore(terms, text)
		if sc == 0 {
			return
		}
		if inSphere != nil && h.CaseID != "" && inSphere[h.CaseID] {
			sc *= 1.5
			why = append(why, "в сфере")
		}
		if h.Stakes == "high" {
			sc *= 1.2
		}
		h.Score, h.Why = math.Round(sc*10)/10, why
		hits = append(hits, h)
	}
	rows, err := s.d.DB.Query(ctx, `SELECT id, title, notes, parent_id FROM dot_watch_items WHERE user_id = ? AND kind = ? AND status IN (?, ?) AND updated_at < ?
		ORDER BY updated_at DESC LIMIT ?`, userID, KindCase, StatusActive, StatusFired, until, recallScan)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var id, title, notes, parent string
		if rows.Scan(&id, &title, &notes, &parent) == nil {
			notes = masks.project(id, notes)
			push(RecallHit{Ref: "case:" + id, Kind: NodeCase, Title: title, Snippet: clip(notes, 240), CaseID: id}, title+" "+notes)
		}
	}
	rows.Close()
	rows, err = s.d.DB.Query(ctx, `SELECT f.id, f.case_id, f.subject, f.text, f.quote, w.title FROM dot_case_facts f JOIN dot_watch_items w ON w.id = f.case_id AND w.user_id = f.user_id
		WHERE f.user_id = ? AND f.replaced_by = '' AND f.created_at < ? AND f.established_at < ? AND w.updated_at < ?
		ORDER BY f.created_at DESC LIMIT ?`, userID, until, until, until, recallScan)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var id, caseID, subject, text, quote, title string
		if rows.Scan(&id, &caseID, &subject, &text, &quote, &title) == nil {
			push(RecallHit{Ref: "fact:" + id, Kind: NodeFact, Title: clip(text, 160), Snippet: "дело «" + clip(title, 80) + "»", CaseID: caseID},
				subject+" "+text+" "+quote+" "+title)
		}
	}
	rows.Close()
	rows, err = s.d.DB.Query(ctx, `SELECT m.id, m.case_id, m.kind, m.label, m.at, m.end_at, COALESCE(m.stakes, ''), w.title FROM dot_case_marks m
		JOIN dot_watch_items w ON w.id = m.case_id AND w.user_id = m.user_id WHERE m.user_id = ? AND m.status IN (?, ?) AND m.updated_at < ? AND w.updated_at < ?
		AND `+activeTimedCase+` ORDER BY m.at DESC LIMIT ?`, userID, MarkFuture, MarkReached, until, until, recallScan)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var h RecallHit
		var kind, title string
		if rows.Scan(&h.Ref, &h.CaseID, &kind, &h.Title, &h.At, &h.EndAt, &h.Stakes, &title) == nil {
			h.Ref, h.Kind = "mark:"+h.Ref, NodeMark
			if h.At > 0 {
				h.Local = localSpan(h.At, h.EndAt, loc)
			}
			h.Snippet = kind + " · дело «" + clip(title, 80) + "»"
			push(h, h.Title+" "+title)
		}
	}
	rows.Close()
	srcs, err := s.ListSources(ctx, userID, 500)
	if err != nil {
		return res, err
	}
	for _, src := range srcs {
		if src.UpdatedAt >= until {
			continue
		}
		push(RecallHit{Ref: "source:" + src.ID, Kind: NodeSource, Title: src.Title, Snippet: clip(src.WhatLivesHere, 240)},
			src.Title+" "+src.Locator+" "+src.WhatLivesHere)
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].ObjectKey != hits[j].ObjectKey {
			return hits[i].ObjectKey
		}
		return hits[i].Score > hits[j].Score
	})
	if len(hits) > 12 {
		hits = hits[:12]
	}
	res.Items = hits
	if len(hits) == 0 {
		res.Exhausted = true
		res.Hint = "В хабе об этом ничего нет (дела, факты, метки, места). Повтор того же запроса ничего не даст: ищи снаружи — search_everywhere с about=<дело или сфера>."
	} else {
		res.Hint = "Открой нужное через context(ref); время меток уже посчитано (local), не пересчитывай."
	}
	return res, nil
}

// sphereMembers is the set of case ids of a sphere (given by id or title): the sphere itself, its children and cases
// linked part_of_sphere to it. nil when no sphere is given or found.
func (s *Service) sphereMembers(ctx context.Context, userID, sphere string) map[string]bool {
	sphere = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(sphere, "sphere:"), "case:"))
	if sphere == "" {
		return nil
	}
	var id string
	if s.d.DB.QueryRow(ctx, `SELECT id FROM dot_watch_items WHERE user_id = ? AND id = ?`, userID, sphere).Scan(&id) != nil {
		rows, err := s.d.DB.Query(ctx, `SELECT id, title FROM dot_watch_items WHERE user_id = ? AND kind = ? ORDER BY updated_at DESC LIMIT 500`, userID, KindCase)
		if err != nil {
			return nil
		}
		want := strings.ToLower(sphere)
		for rows.Next() {
			var cid, title string
			if rows.Scan(&cid, &title) == nil && strings.Contains(strings.ToLower(title), want) {
				id = cid
				break
			}
		}
		rows.Close()
	}
	if id == "" {
		return nil
	}
	out := map[string]bool{id: true}
	frontier := []string{id}
	for depth := 0; depth < 3 && len(frontier) > 0; depth++ {
		var next []string
		for _, p := range frontier {
			rows, err := s.d.DB.Query(ctx, `SELECT id FROM dot_watch_items WHERE user_id = ? AND parent_id = ?`, userID, p)
			if err != nil {
				continue
			}
			for rows.Next() {
				var c string
				if rows.Scan(&c) == nil && !out[c] {
					out[c] = true
					next = append(next, c)
				}
			}
			rows.Close()
		}
		frontier = next
	}
	rows, err := s.d.DB.Query(ctx, `SELECT from_id FROM dot_edges WHERE user_id = ? AND rel = ? AND to_id = ? AND closed_at = 0`, userID, RelPartOfSphere, id)
	if err == nil {
		for rows.Next() {
			var c string
			if rows.Scan(&c) == nil {
				out[c] = true
			}
		}
		rows.Close()
	}
	return out
}

// ---- context: open one node ----

// RankedSource is a place where to look for a node, with what it gave.
type RankedSource struct {
	Source
	Via    string  `json:"via"` // the node it is linked through: the case itself or its sphere
	Weight float64 `json:"weight"`
}

// Neighbor is a node linked to the one that was opened.
type Neighbor struct {
	Rel       string  `json:"rel"`
	Direction string  `json:"direction"` // out | in
	Kind      string  `json:"kind"`
	ID        string  `json:"id"`
	Title     string  `json:"title,omitempty"`
	Weight    float64 `json:"weight"`
	EdgeID    string  `json:"edgeId"`
}

// NodeContext is a node opened: its card, where to look, its live marks with the collisions the hub counted, and its
// neighbours.
type NodeContext struct {
	OK            bool                  `json:"ok"`
	Kind          string                `json:"kind"`
	ID            string                `json:"id"`
	Title         string                `json:"title"`
	Notes         string                `json:"notes,omitempty"`
	Lifecycle     string                `json:"lifecycle,omitempty"`
	Spheres       []string              `json:"spheres,omitempty"`
	WhereToLook   []RankedSource        `json:"whereToLook"`
	Marks         []CaseMark            `json:"marks,omitempty"`
	Collisions    []TimeMarginCollision `json:"collisions,omitempty"`
	MarginMin     *int                  `json:"marginMin,omitempty"`
	Neighbors     []Neighbor            `json:"neighbors"`
	OpenQuestions []string              `json:"openQuestions"`
	Hint          string                `json:"hint"`
}

// InspectNodeContext opens a node of the graph. For a case or a sphere: the places linked to it and to its spheres,
// ranked (the person's own first, then tail risk, then use), its live marks and their collisions with the marks of the
// person's other cases, and its neighbours. For a place: the cases and spheres it is about. For a person or a key: their
// links.
func (s *Service) InspectNodeContext(ctx context.Context, userID, nodeKind, nodeID string) (NodeContext, error) {
	nodeKind = strings.TrimSpace(nodeKind)
	nodeID = strings.TrimSpace(nodeID)
	if k, id, ok := strings.Cut(nodeID, ":"); ok && graphKinds[k] && nodeKind == "" {
		nodeKind, nodeID = k, id
	}
	if nodeID == "" {
		return NodeContext{}, httpx.Invalid("id", "Нужен id узла: case:<id>, source:<id>, person:<ref>")
	}
	out := NodeContext{OK: true, Kind: nodeKind, ID: nodeID, WhereToLook: []RankedSource{}, Neighbors: []Neighbor{}, OpenQuestions: []string{}}
	switch nodeKind {
	case NodeCase, NodeSphere:
		var parent, life string
		if err := s.d.DB.QueryRow(ctx, `SELECT w.title, w.notes, w.parent_id, COALESCE(st.lifecycle, '') FROM dot_watch_items w
			LEFT JOIN dot_case_state st ON st.case_id = w.id WHERE w.id = ? AND w.user_id = ?`, nodeID, userID).Scan(&out.Title, &out.Notes, &parent, &life); err != nil {
			return NodeContext{}, httpx.New(404, "node_not_found", "Нет такого дела или сферы: "+nodeID+". Найди его через recall.")
		}
		masks, err := memoryMasks(ctx, s.d.DB, userID, nodeID)
		if err != nil {
			return out, err
		}
		out.Notes = masks.project(nodeID, out.Notes)
		out.Lifecycle = life
		if life == LifecycleOngoing {
			out.Kind = NodeSphere
		}
		via := map[string]string{nodeID: out.Title}
		for _, sp := range s.spheresOf(ctx, userID, nodeID, parent) {
			out.Spheres = append(out.Spheres, sp.title)
			via[sp.id] = sp.title
		}
		ranked, err := s.rankedSourcesVia(ctx, userID, via)
		if err != nil {
			return NodeContext{}, err
		}
		out.WhereToLook = ranked
		rows, err := s.d.DB.Query(ctx, `SELECT `+markSelectColumns+` FROM dot_case_marks m WHERE case_id = ? AND user_id = ? AND status IN (?, ?) AND `+activeTimedCase+` ORDER BY at`,
			nodeID, userID, MarkFuture, MarkReached)
		if err != nil {
			return NodeContext{}, err
		}
		for rows.Next() {
			m, err := scanMark(rows)
			if err == nil {
				out.Marks = append(out.Marks, m)
			}
		}
		rows.Close()
		for _, m := range out.Marks {
			if m.At <= 0 {
				continue
			}
			cs, err := s.ComputeMarkCollisions(ctx, userID, nodeID, m.At, m.EndAt, 0)
			if err != nil {
				return NodeContext{}, err
			}
			out.Collisions = append(out.Collisions, cs...)
			for _, c := range cs {
				out.OpenQuestions = append(out.OpenQuestions, "«"+m.Label+"» и «"+c.OtherLabel+"» ("+c.Local+"): "+c.Severity)
			}
		}
		out.MarginMin = minMargin(out.Collisions)
	case NodeSource:
		src, err := s.GetSource(ctx, userID, nodeID)
		if err != nil {
			return NodeContext{}, err
		}
		out.Title, out.Notes = src.Title, src.WhatLivesHere
		out.WhereToLook = []RankedSource{{Source: src, Via: "self", Weight: 1}}
	case NodePerson, NodeKey, NodeEvent, NodeMark, NodeFact:
		out.Title = nodeID
	default:
		return NodeContext{}, httpx.Invalid("kind", "Вид узла: case, sphere, source, person, key, event, mark, fact")
	}
	edges, err := s.EdgesOf(ctx, userID, nodeKind, nodeID, 30)
	if err != nil {
		return NodeContext{}, err
	}
	for _, e := range edges {
		n := Neighbor{Rel: e.Rel, Weight: e.Weight, EdgeID: e.ID}
		if e.FromID == nodeID {
			n.Direction, n.Kind, n.ID = "out", e.ToKind, e.ToID
		} else {
			n.Direction, n.Kind, n.ID = "in", e.FromKind, e.FromID
		}
		n.Title = s.nodeTitle(ctx, userID, n.Kind, n.ID)
		out.Neighbors = append(out.Neighbors, n)
	}
	switch {
	case len(out.Collisions) > 0:
		out.Hint = "Хаб уже посчитал запас времени (marginMin, collisions): не пересчитывай, решай, что делать с пересечением."
	case len(out.WhereToLook) > 0:
		out.Hint = "Ищи сначала в whereToLook (search_everywhere с about=этот узел, scope=known)."
	default:
		out.Hint = "Известных мест для этого узла нет: search_everywhere со scope=auto, а найденное привяжи через link."
	}
	return out, nil
}

// rankedSourcesVia gives the places linked about_source to any of the given nodes (case id → its title), ranked.
func (s *Service) rankedSourcesVia(ctx context.Context, userID string, via map[string]string) ([]RankedSource, error) {
	best := map[string]RankedSource{}
	for nodeID, title := range via {
		rows, err := s.d.DB.Query(ctx, `SELECT to_id, weight FROM dot_edges WHERE user_id = ? AND from_kind IN (?, ?) AND from_id = ? AND rel = ? AND to_kind = ? AND closed_at = 0`,
			userID, NodeCase, NodeSphere, nodeID, RelAboutSource, NodeSource)
		if err != nil {
			return nil, err
		}
		type pair struct {
			id string
			w  float64
		}
		var ps []pair
		for rows.Next() {
			var p pair
			if rows.Scan(&p.id, &p.w) == nil {
				ps = append(ps, p)
			}
		}
		rows.Close()
		for _, p := range ps {
			if cur, ok := best[p.id]; ok && cur.Weight >= p.w {
				continue
			}
			src, err := s.GetSource(ctx, userID, p.id)
			if err != nil {
				continue
			}
			best[p.id] = RankedSource{Source: src, Via: title, Weight: p.w}
		}
	}
	out := make([]RankedSource, 0, len(best))
	for _, r := range best {
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.Origin == SourceOriginUser) != (b.Origin == SourceOriginUser) {
			return a.Origin == SourceOriginUser
		}
		if math.Abs(a.TailRisk-b.TailRisk) > 0.05 {
			return a.TailRisk > b.TailRisk
		}
		return a.Use*math.Log1p(a.Weight) > b.Use*math.Log1p(b.Weight)
	})
	return out, nil
}

func (s *Service) nodeTitle(ctx context.Context, userID, kind, id string) string {
	var title string
	switch kind {
	case NodeCase, NodeSphere:
		_ = s.d.DB.QueryRow(ctx, `SELECT title FROM dot_watch_items WHERE id = ? AND user_id = ?`, id, userID).Scan(&title)
	case NodeSource:
		_ = s.d.DB.QueryRow(ctx, `SELECT title FROM dot_sources WHERE id = ? AND user_id = ?`, id, userID).Scan(&title)
	case NodeMark:
		_ = s.d.DB.QueryRow(ctx, `SELECT label FROM dot_case_marks WHERE id = ? AND user_id = ?`, id, userID).Scan(&title)
	}
	return title
}
