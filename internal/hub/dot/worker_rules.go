package dot

import (
	"context"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// CurrentWorkerRules reports the effective decisions of the same gates that
// render the prompt and govern starting work. Keep this out of FilterConfig:
// reading or saving a threshold must never set any of these permissions.
func (s *Service) CurrentWorkerRules(ctx context.Context, userID string) *hubproto.DotWorkerRules {
	if s.d.DB == nil || s.d.Gate == nil || strings.TrimSpace(userID) == "" {
		return nil
	}
	code := s.codeWorkEnabledFor(ctx, userID)
	return &hubproto.DotWorkerRules{
		CodeWork:  code,
		Promises:  code && s.promisesEnabledFor(ctx, userID),
		Incidents: code && s.incidentsEnabledFor(ctx, userID),
	}
}
