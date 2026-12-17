package convo

import (
	"context"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// ExpireTests uses the reversible conversation delete, never unlinks CLI
// transcripts. A background app run can be a live reference from another app.
func (r *Runtime) ExpireTests(ctx context.Context, before wire.Ms) {
	budget := 20
	for _, v := range r.views() {
		if ctx.Err() != nil || budget == 0 {
			return
		}
		if v.deleted || !expiredTest(v.rec, before) {
			continue
		}
		budget--
		r.Do(ctx, "", wire.ConversationDeleteCmd{OpID: "expire-" + newID(), ID: v.rec.ID, ExpireTestBefore: before})
	}
}
func expiredTest(c wire.Conversation, before wire.Ms) bool {
	last := max(c.CreatedAt, c.LastActivityAt, c.LastPromptAt, c.SeenAt)
	return c.Test && c.From == nil && !c.Pinned && c.Gate == nil && c.Queue.Count == 0 && c.Goal == nil &&
		(c.State.K == wire.StateStopped || c.State.K == wire.StateGone) && last > 0 && last < before
}
