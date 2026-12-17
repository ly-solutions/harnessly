package history

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

const (
	searchLimitDefault  = 12
	searchLimitMax      = 40
	searchConversations = 400
	searchRowsPerChat   = 96
	searchPageChats     = 32
	searchBodyMax       = 16384
)

// SearchScoped finds matching conversations and message snippets across the user's own chats and/or
// accessible team spaces. Machine lists MUST be pre-authorized by the caller.
func SearchScoped(ctx context.Context, db *store.DB, userID string, ownMachines, teamMachines []string, query, scope string, limit int) (hubproto.HistorySearchResult, error) {
	return searchScoped(ctx, db, userID, ownMachines, teamMachines, query, scope, limit, nil)
}

type replyWindow struct{ from, through int64 }

// RecentOwnerReplies is for short-lived work hints. A newer user question or a
// matching title must not displace a useful answer from the same chat. As for
// SearchScoped, the caller authorizes the machines. No team or title fallback.
func RecentOwnerReplies(ctx context.Context, db *store.DB, owner string, machines []string, query string, from, through time.Time) ([]hubproto.HistorySearchHit, error) {
	if owner == "" || from.IsZero() || through.Before(from) {
		return nil, nil
	}
	w := &replyWindow{from: from.UnixMilli(), through: through.UnixMilli()}
	r, err := searchScoped(ctx, db, owner, machines, nil, query, "mine", searchLimitMax, w)
	return r.Hits, err
}

func searchScoped(ctx context.Context, db *store.DB, userID string, ownMachines, teamMachines []string, query, scope string, limit int, replies *replyWindow) (hubproto.HistorySearchResult, error) {
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope != "mine" && scope != "team" {
		scope = "all"
	}
	if limit <= 0 {
		limit = searchLimitDefault
	}
	if limit > searchLimitMax {
		limit = searchLimitMax
	}
	q := strings.TrimSpace(query)
	out := hubproto.HistorySearchResult{Query: q, Scope: scope, Hits: []hubproto.HistorySearchHit{}}
	if q == "" || db == nil {
		return out, nil
	}

	ownSet := map[string]bool{}
	for _, m := range ownMachines {
		if m != "" {
			ownSet[m] = true
		}
	}
	allowed := map[string]bool{}
	if scope == "mine" || scope == "all" {
		for m := range ownSet {
			allowed[m] = true
		}
	}
	if scope == "team" || scope == "all" {
		for _, m := range teamMachines {
			if m != "" {
				if scope == "team" && ownSet[m] {
					continue
				}
				allowed[m] = true
			}
		}
	}
	if len(allowed) == 0 {
		return out, nil
	}

	tokens := searchTokens(q)
	if len(tokens) == 0 {
		return out, nil
	}

	// Build IN clause for authorized machines so SQLite and Postgres both stay strictly scoped.
	mList := make([]string, 0, len(allowed))
	for m := range allowed {
		mList = append(mList, m)
	}
	sort.Strings(mList)
	placeholders := strings.Repeat("?,", len(mList))
	placeholders = placeholders[:len(placeholders)-1]

	type convMeta struct {
		machineID string
		convID    string
		ownerID   string
		title     string
		lastMs    int64
		shared    bool
	}
	convs := map[string]convMeta{}
	var ordered []convMeta
	convArgs := make([]any, 0, len(mList)+1)
	for _, m := range mList {
		convArgs = append(convArgs, m)
	}
	record := "record"
	if replies != nil {
		record = "''" // Do not fetch or match conversation titles for work hints.
	}
	convSQL := `SELECT machine_id, conv_id, owner_id, ` + record + `, COALESCE(last_activity_ms, last_prompt_ms, updated_at)
		FROM history_conversations
		WHERE machine_id IN (` + placeholders + `) AND record IS NOT NULL AND deleted_at IS NULL`
	if scope == "mine" {
		convSQL += ` AND owner_id = ?`
		convArgs = append(convArgs, userID)
	} else if scope == "team" {
		convSQL += ` AND owner_id <> ?`
		convArgs = append(convArgs, userID)
	}
	convSQL += ` ORDER BY COALESCE(last_activity_ms, last_prompt_ms, updated_at) DESC, machine_id, conv_id LIMIT ?`
	convArgs = append(convArgs, searchConversations+1)

	rows, err := db.Query(ctx, convSQL, convArgs...)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var mID, cID, ownerID, rec string
		var lastMs int64
		if err := rows.Scan(&mID, &cID, &ownerID, &rec, &lastMs); err != nil {
			rows.Close()
			return out, err
		}
		if len(ordered) == searchConversations {
			out.Partial = true
			break
		}
		if scope == "mine" && ownerID != userID {
			continue
		}
		var title string
		if replies == nil {
			title = extractConvTitle(rec)
		}
		convs[mID+"\x00"+cID] = convMeta{
			machineID: mID,
			convID:    cID,
			ownerID:   ownerID,
			title:     title,
			lastMs:    lastMs,
			shared:    ownerID != userID,
		}
		ordered = append(ordered, convs[mID+"\x00"+cID])
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	out.Conversations = len(ordered)
	if len(convs) == 0 {
		return out, nil
	}

	bestByConv := map[string]hubproto.HistorySearchHit{}
	// 1. Title matches on authorized conversations.
	for key, cm := range convs {
		if cm.title != "" && matchesAllTokens(cm.title, tokens) {
			bestByConv[key] = hubproto.HistorySearchHit{
				ConvID:    cm.convID,
				MachineID: cm.machineID,
				OwnerID:   cm.ownerID,
				Title:     cm.title,
				Snippet:   cm.title,
				Kind:      "title",
				AtMs:      cm.lastMs,
				Shared:    cm.shared,
			}
		}
	}

	// Bound the index scan BEFORE looking at a body. The previous LIKE on the
	// machine's entire transcript regularly exhausted the agent's RPC timeout.
	// One branch per authorized chat uses history_entries_time on both databases.
	// Look up visible turns after the cap. Never search tool arguments or raw JSON.
	entryBounds, visible := "", ""
	if replies != nil {
		// The range uses history_entries_time. Limit the index scan first,
		// then drop tool and user rows before transferring any bodies.
		entryBounds = " AND at_ms BETWEEN ? AND ?"
		visible = " WHERE e.kind IN ('say','assistant') AND t.left_after IS NULL"
	}
	for start := 0; start < len(ordered); start += searchPageChats {
		page := ordered[start:min(start+searchPageChats, len(ordered))]
		branches := make([]string, 0, len(page))
		args := make([]any, 0, len(page)*2)
		for _, cm := range page {
			branches = append(branches, `SELECT * FROM (
  SELECT machine_id,conv_id,entry_id,turn_id,kind,at_ms,ord,body FROM history_entries
  WHERE machine_id=? AND conv_id=?`+entryBounds+` ORDER BY at_ms DESC,ord DESC LIMIT ? ) AS recent`)
			args = append(args, cm.machineID, cm.convID)
			if replies != nil {
				args = append(args, replies.from, replies.through, searchRowsPerChat)
			} else {
				args = append(args, searchRowsPerChat+1)
			}
		}
		// Do not move the kind filter inside the LIMIT: very long machine-only turns
		// must also fit the budget. The sentinel row detects incomplete coverage.
		sql := `SELECT e.machine_id,e.conv_id,e.entry_id,COALESCE(e.turn_id,''),e.kind,e.at_ms,
 CASE WHEN t.left_after IS NULL AND e.kind IN ('user','say','assistant','prompt')
 THEN substr(e.body,1,?) ELSE '' END
 FROM (` + strings.Join(branches, " UNION ALL ") + `) AS e
 LEFT JOIN history_turns t ON t.machine_id=e.machine_id AND t.conv_id=e.conv_id AND t.turn_id=e.turn_id` + visible + `
 ORDER BY e.machine_id,e.conv_id,e.at_ms DESC,e.ord DESC`
		erows, err := db.Query(ctx, sql, append([]any{searchBodyMax + 1}, args...)...)
		if err != nil {
			return out, err
		}
		seen := map[string]int{}
		for erows.Next() {
			var mID, cID, eID, tID, kind, body string
			var atMs int64
			if err := erows.Scan(&mID, &cID, &eID, &tID, &kind, &atMs, &body); err != nil {
				erows.Close()
				return out, err
			}
			key := mID + "\x00" + cID
			cm, ok := convs[key]
			if !ok {
				continue
			}
			seen[key]++
			if seen[key] > searchRowsPerChat {
				out.Partial = true
				continue
			}
			if body == "" {
				continue
			}
			if utf8.RuneCountInString(body) > searchBodyMax {
				out.Partial = true
				continue
			}
			out.Entries++
			if prev, ok := bestByConv[key]; ok && prev.Kind != "title" && prev.AtMs >= atMs {
				continue
			}
			plain := extractEntryText(body)
			if plain == "" || !matchesAllTokens(plain, tokens) {
				continue
			}
			bestByConv[key] = hubproto.HistorySearchHit{ConvID: cm.convID, EntryID: eID, TurnID: tID, MachineID: cm.machineID, OwnerID: cm.ownerID, Title: cm.title, Snippet: snippetAround(plain, tokens[0], 260), Kind: kind, AtMs: atMs, Shared: cm.shared}
		}
		erows.Close()
		if err := erows.Err(); err != nil {
			return out, err
		}
	}
	if out.Partial {
		out.Coverage = fmt.Sprintf("Recent history only: up to %d conversations, newest %d rows per chat. Long entries may be omitted. An empty result is inconclusive; open the relevant conversation.", searchConversations, searchRowsPerChat)
	}

	hits := make([]hubproto.HistorySearchHit, 0, len(bestByConv))
	for _, h := range bestByConv {
		hits = append(hits, h)
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].AtMs != hits[j].AtMs {
			return hits[i].AtMs > hits[j].AtMs
		}
		if hits[i].ConvID == hits[j].ConvID {
			return hits[i].MachineID < hits[j].MachineID
		}
		return hits[i].ConvID < hits[j].ConvID
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out.Hits = hits
	return out, nil
}

func searchTokens(q string) []string {
	fields := strings.Fields(strings.ToLower(q))
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		f = strings.Trim(f, `"'.,;:!?()[]`)
		if utf8.RuneCountInString(f) >= 2 {
			out = append(out, f)
		}
	}
	if len(out) == 0 && strings.TrimSpace(q) != "" {
		out = append(out, strings.ToLower(strings.TrimSpace(q)))
	}
	if len(out) > 6 {
		out = out[:6]
	}
	return out
}

func matchesAllTokens(text string, tokens []string) bool {
	low := strings.ToLower(text)
	for _, tok := range tokens {
		if !strings.Contains(low, tok) {
			return false
		}
	}
	return true
}

func extractConvTitle(recordJSON string) string {
	var m map[string]any
	if json.Unmarshal([]byte(recordJSON), &m) != nil {
		return ""
	}
	for _, k := range []string{"title", "name", "label"} {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func extractEntryText(bodyJSON string) string {
	var m map[string]any
	if json.Unmarshal([]byte(bodyJSON), &m) != nil {
		return ""
	}
	var parts []string
	for _, k := range []string{"text", "md", "content", "prompt", "summary", "message"} {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			parts = append(parts, strings.TrimSpace(s))
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, " ")
	}
	return ""
}

func snippetAround(text, token string, maxRunes int) string {
	clean := strings.Join(strings.Fields(text), " ")
	runes := []rune(clean)
	if len(runes) <= maxRunes {
		return clean
	}
	low := strings.ToLower(clean)
	idx := strings.Index(low, strings.ToLower(token))
	if idx < 0 {
		return string(runes[:maxRunes]) + "…"
	}
	runeIdx := utf8.RuneCountInString(low[:idx])
	start := runeIdx - maxRunes/3
	if start < 0 {
		start = 0
	}
	end := start + maxRunes
	if end > len(runes) {
		end = len(runes)
		start = max(0, end-maxRunes)
	}
	prefix := ""
	if start > 0 {
		prefix = "…"
	}
	suffix := ""
	if end < len(runes) {
		suffix = "…"
	}
	return prefix + string(runes[start:end]) + suffix
}
