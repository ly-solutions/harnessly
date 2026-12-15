package dot

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// A room identifies a stream. The queue may combine only continuations
// within that stream that agree on the topic and the existing case.
type burstScope struct {
	user, mode, chat, segment, route, watch string
	subject                                 burstSubject
	individual                              string
	part                                    int
}

type burstSubject struct {
	order, entity, reply, object string
}

func subjectOfMessage(e BusDeltaContext) burstSubject {
	return burstSubject{
		order:  firstNonEmpty(e.Facts["order_id"], e.Facts["orderId"]),
		entity: firstNonEmpty(e.Facts["entity_id"], e.Facts["entityId"]),
		reply:  e.Facts["reply_to"],
	}
}

type chatEntry struct {
	idx   int
	run   WorkerRun
	e     BusDeltaContext
	scope burstScope
}

// This only separates messages. No term found in a chat authorizes a
// read, binds a case or proves that a stated condition was satisfied.
func (s *Service) chatSubject(ctx context.Context, r WorkerRun, e BusDeltaContext) (burstSubject, bool) {
	if len(e.Batch) != 0 || e.BatchTotal > 0 || (e.Mine && e.Facts["reply_to"] != "") {
		return burstSubject{}, false
	}
	text := s.runText(ctx, r)
	if ctx.Err() != nil || onlyWhen.MatchString(strings.Join(strings.Fields(text), " ")) {
		// Combining the conditional message disables the single-subject
		// policy. A personal reply also requires its exact parent.
		return burstSubject{}, false
	}
	if _, ok := alertOf(text); ok {
		// Compare incident state in routeAlert, including recovery.
		return burstSubject{}, false
	}
	refs := ExtractRefs(strings.ToUpper(text))
	for _, word := range strings.Fields(text) {
		if link := exactObjectLink(strings.Trim(word, "<>()[]{}«».,:;!?\"")); link.path != "" {
			refs = append(refs, link.path)
		}
	}
	slices.Sort(refs)
	refs = slices.Compact(refs)
	if len(refs) > 1 {
		return burstSubject{}, false
	}
	key := subjectOfMessage(e)
	if len(refs) == 1 {
		key.object = refs[0]
	}
	return key, true
}

func (s *Service) sameLiveSubject(ctx context.Context, run WorkerRun, e BusDeltaContext, live WorkerRun, prior BusDeltaContext) bool {
	if e.Type != "chat.message" {
		return true
	}
	if prior.Type != e.Type || run.WatchItemID != live.WatchItemID {
		return false
	}
	// A live chat has already seen its previous burst. A new individual
	// reply can continue it with its own token. Do not flatten a new burst
	// into a join, and do not inherit an older mixed or partial subject.
	if prior.BatchTotal > len(prior.Batch)+1 {
		return false
	}
	for _, member := range prior.Batch {
		if member.Segment != prior.Segment || len(member.Batch) > 0 || subjectOfMessage(member) != subjectOfMessage(prior) {
			return false
		}
	}
	// Keep the full original live.PromptContext for runText: it also
	// checks the references and conditions of all earlier messages.
	prior.Batch, prior.BatchTotal = nil, 0
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	a, ok := s.chatSubject(ctx, run, e)
	if !ok {
		return false
	}
	b, ok := s.chatSubject(ctx, live, prior)
	return ok && a == b
}

// Check the owner, lease and original payload of every row in the same
// transaction. If a second dispatcher has claimed a member, the queue must
// never hide it under a leader that did not receive its words.
func (s *Service) mergeBurst(ctx context.Context, items []chatEntry) (WorkerRun, error) {
	lead := items[len(items)-1]
	for _, prev := range items[:len(items)-1] {
		lead.e.Batch = append(lead.e.Batch, prev.e)
	}
	raw, err := json.Marshal(lead.e)
	if err != nil {
		return WorkerRun{}, err
	}
	now := store.Ms(s.d.Now())
	const current = ` WHERE id=? AND user_id=? AND status=? AND prompt_context=? AND watch_item_id=? AND COALESCE(recover_at,0)=0`
	err = s.d.DB.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		for _, entry := range items {
			run := entry.run
			update := `UPDATE dot_worker_runs SET prompt_context=?`
			args := []any{string(raw)}
			if run.ID != lead.run.ID {
				update = `UPDATE dot_worker_runs SET status=?,skip_reason='coalesced',report_outcome=?,finished_at=?`
				args = []any{RunSkipped, "coalesced:" + lead.run.ID, now}
			}
			res, err := q.Exec(ctx, update+current, append(args, run.ID, run.UserID, RunQueued, run.PromptContext, run.WatchItemID)...)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return ErrCaseChanged
			}
		}
		return nil
	})
	if err != nil {
		return WorkerRun{}, err
	}
	lead.run.PromptContext = string(raw)
	return lead.run, nil
}
