package analytics

import (
	"net/http"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/authz"
	"github.com/ly-solutions/harnessly/internal/hub/efficiency"
	"github.com/ly-solutions/harnessly/internal/hub/features"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// efficiencyChannels is the launch-channel breakdown for the board's selected scope and period.
func (s *Service) efficiencyChannels(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	ctx := r.Context()
	st := s.db.S()
	personal := r.URL.Query().Get("personal") == "1"
	var x *orgScope
	var err error
	if personal {
		x, err = s.memberScope(ctx, st, p, r)
	} else {
		x, err = s.orgScope(ctx, st, p, r, authz.Money)
	}
	if err != nil {
		return err
	}
	if s.flags == nil || !s.flags.On(ctx, x.org.ID, features.Efficiency) || s.sw == nil || !s.sw.On(ctx, efficiency.SwitchOverview, p.User.Email, "") {
		return httpx.ErrNotFound
	}
	period, err := parsePeriod(r.URL.Query(), x.loc, x.now)
	if err != nil {
		return err
	}
	filter := x.filter(period.ms())
	filter.LiveOnly = false
	if personal {
		filter.UserID = p.User.ID
	} else {
		filter.Funding = store.FundingOrg
	}
	sessions, err := st.ScopeSessions(ctx, filter)
	if err != nil {
		return err
	}
	channels, err := efficiency.SessionChannels(ctx, st, sessions)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, struct {
		Channels []efficiency.OverviewChannel `json:"channels"`
	}{channels})
	return nil
}
