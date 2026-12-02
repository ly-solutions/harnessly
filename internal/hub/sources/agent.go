package sources

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Admit checks a machine's signed request over its body (link.Dialer.AdmitSources).
type Admit func(r *http.Request, body []byte) (store.Machine, error)

// Handler is POST /agent/sources: a machine's batch of a beat, acknowledgements of bindings and commits. Any replica
// answers it: the epoch in the database fences a stale holder, not the replica that holds the link.
func (s *Service) Handler(admit Admit) http.Handler {
	return httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		body, err := io.ReadAll(io.LimitReader(r.Body, hubproto.MaxSourcesBody+1))
		if err != nil {
			return httpx.Invalid("body", "Не удалось прочитать запрос")
		}
		if len(body) > hubproto.MaxSourcesBody {
			return httpx.New(http.StatusRequestEntityTooLarge, "too_large", "Слишком большой запрос")
		}
		m, err := admit(r, body)
		if err != nil {
			return err
		}
		var batch hubproto.SourcesBatch
		if err := json.Unmarshal(body, &batch); err != nil {
			return httpx.Invalid("body", "Некорректный запрос")
		}
		ans, err := s.Serve(r, m.ID, batch)
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		httpx.WriteJSON(w, http.StatusOK, ans)
		return nil
	})
}

// Serve handles one batch of a machine: the acknowledgements first (a commit of a binding just taken counts on it),
// then the commits in their order, then the beat, whose answer is the machine's list of bindings.
func (s *Service) Serve(r *http.Request, machine string, batch hubproto.SourcesBatch) (hubproto.SourcesAnswer, error) {
	ctx := r.Context()
	var ans hubproto.SourcesAnswer
	if err := s.ack(ctx, machine, batch.Bound); err != nil {
		return ans, err
	}
	if err := s.publishTools(ctx, machine, batch.Tools); err != nil {
		s.log.Warn("catalogs not kept", "machine", machine, "error", err)
	}
	if len(batch.OAuth) > 0 || batch.Beat != nil {
		ans.OAuth = s.takeSpool(ctx, machine, batch)
	}
	var bindingChanged bool
	for _, c := range batch.Commits {
		res, err := s.Commit(ctx, machine, c)
		if err != nil {
			// The rest of the batch is not lost: the machine sends every frame of it again.
			s.log.Warn("commit failed", "machine", machine, "source", c.Source, "error", err)
			res = hubproto.CommitResult{Source: c.Source, CommitID: c.CommitID, Result: "", Error: "try again"}
		}
		bindingChanged = bindingChanged || res.Result == hubproto.CommitChanged
		ans.Commits = append(ans.Commits, res)
	}
	if batch.Spool != nil {
		sp, err := s.spool(ctx, machine, *batch.Spool)
		if err != nil {
			return ans, err
		}
		ans.Spool = sp
	}
	if batch.Beat != nil {
		if err := s.beat(ctx, machine, *batch.Beat); err != nil {
			return ans, err
		}
	}
	if batch.Beat != nil || bindingChanged {
		list, err := s.ListFor(ctx, machine)
		if err != nil {
			return ans, err
		}
		ans.Bindings = &list
	}
	return ans, nil
}

// ConnHandler is POST /agent/conn: an agent's request about the connections the hub keeps, signed by its machine. who
// says whose the machine is: its owner and the owner's organization there.
func (s *Service) ConnHandler(admit Admit, who func(r *http.Request, m store.Machine) (Caller, error)) http.Handler {
	return httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		body, err := io.ReadAll(io.LimitReader(r.Body, hubproto.MaxConnBody+1))
		if err != nil {
			return httpx.Invalid("body", "Не удалось прочитать запрос")
		}
		if len(body) > hubproto.MaxConnBody {
			return httpx.New(http.StatusRequestEntityTooLarge, "too_large", "Слишком большой запрос")
		}
		m, err := admit(r, body)
		if err != nil {
			return err
		}
		var req hubproto.ConnRequest
		if err := json.Unmarshal(body, &req); err != nil {
			return httpx.Invalid("body", "Некорректный запрос")
		}
		by, err := who(r, m)
		if err != nil {
			return err
		}
		var ans hubproto.ConnAnswer
		switch req.Op {
		case hubproto.ConnOpTools:
			if ans.Connections, err = s.Catalog(r.Context(), by); err != nil {
				return err
			}
		case hubproto.ConnOpCall, hubproto.ConnOpCallPinned:
			if req.Call == nil {
				return httpx.Invalid("call", "Нет вызова")
			}
			if req.Op == hubproto.ConnOpCallPinned {
				if req.Call.Version <= 0 {
					return httpx.Invalid("version", "Укажите версию подключения")
				}
				req.Call.ViaHolder = true
			} else {
				req.Call.Version = 0 // Keep the legacy operation compatible with older holders.
			}
			res, body, err := s.CallStreaming(r.Context(), by, *req.Call)
			if err != nil {
				return err
			}
			if body != nil {
				// An answer larger than a frame: the result itself as the body, read from the holder as it is written here.
				defer body.Close()
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set(hubproto.ConnStreamOutcome, res.Outcome)
				w.Header().Set("Content-Length", strconv.FormatInt(res.Stream.Size, 10))
				w.WriteHeader(http.StatusOK)
				if _, err := io.Copy(w, body); err != nil {
					s.log.Info("a large answer cut", "connection", req.Call.Connection, "error", err)
					panic(http.ErrAbortHandler) // the caller sees a cut body, never a whole wrong one
				}
				return nil
			}
			ans.Call = &res
		case hubproto.ConnOpCutover:
			if req.Cutover == nil {
				return httpx.Invalid("cutover", "Нет подключения")
			}
			a, err := s.Cutover(r.Context(), by, *req.Cutover)
			if err != nil {
				return err
			}
			ans.Cutover = &a
		case hubproto.ConnOpMove:
			b, err := s.Move(r.Context(), by, req.Connection, by.Machine)
			if err != nil {
				return err
			}
			ans.Moved = &b
		case hubproto.ConnOpRelease:
			rel, err := s.Release(r.Context(), by, req.Connection)
			if err != nil {
				return err
			}
			ans.Release = &rel
		case hubproto.ConnOpOAuthSet:
			if req.OAuth == nil {
				return httpx.Invalid("oauth", "Нет настроек OAuth")
			}
			if err := s.OAuthFor(r.Context(), by, req.Connection, *req.OAuth); err != nil {
				if errors.Is(err, ErrInvalid) {
					return httpx.Invalid("oauth", err.Error())
				}
				return err
			}
		case hubproto.ConnOpOAuthStart:
			u, err := s.StartOAuth(r.Context(), by, req.Connection)
			if err != nil {
				var oe *OAuthError
				if errors.As(err, &oe) {
					return httpx.New(http.StatusUnauthorized, oe.Code, oe.Message)
				}
				if errors.Is(err, ErrInvalid) {
					return httpx.Invalid("connection", err.Error())
				}
				return err
			}
			ans.URL = u
		default:
			return httpx.Invalid("op", "Неизвестная операция")
		}
		w.Header().Set("Cache-Control", "no-store")
		httpx.WriteJSON(w, http.StatusOK, ans)
		return nil
	})
}
