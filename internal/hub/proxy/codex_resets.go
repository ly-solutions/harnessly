package proxy

import (
	"net/http"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
)

// codexResetsPath: GET answers the news of Codex resets (internal/resetnews.News), the same for everybody signed in,
// whatever machine is named: it is about OpenAI and not about a machine.
const codexResetsPath = "/api/v2/codex-resets"

func (s *Service) serveCodexResets(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, s.codexResets.News(r.Context()))
}
