package main

import (
	"errors"
	"net/http"
	"strings"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/cliconn"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/sameorigin"
)

func cliConnectionRoutes(d deps) []gate.Route {
	return cliConnectionRoutesOf(d, cliconn.New())
}

func cliConnectionRoutesOf(d deps, svc *cliconn.Service) []gate.Route {
	base := platformAPI + "/cli-connections"
	under := func(r *http.Request, p string) (string, bool) {
		for _, prefix := range []string{p + "/", "/agents" + p + "/"} {
			if rest, ok := strings.CutPrefix(r.URL.Path, prefix); ok && rest != "" {
				return rest, true
			}
		}
		return "", false
	}
	pageOK := func(w http.ResponseWriter, r *http.Request) bool {
		if sameorigin.Refuse(w, r) {
			return false
		}
		if !d.SessionOK(r) {
			connJSON(w, http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
			return false
		}
		return true
	}
	notAllowed := func(w http.ResponseWriter) {
		connJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
	}

	refusal := func(w http.ResponseWriter, err error) {
		switch {
		case errors.Is(err, cliconn.ErrNotFound):
			connJSON(w, http.StatusNotFound, map[string]string{"error": "not-found"})
		case errors.Is(err, cliconn.ErrBadRequest):
			connJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
		case errors.Is(err, cliconn.ErrUnsupported):
			connJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported"})
		case errors.Is(err, cliconn.ErrDenied):
			connJSON(w, http.StatusUnauthorized, map[string]string{"error": "denied"})
		default:
			connJSON(w, http.StatusBadGateway, map[string]string{"error": "failed"})
		}
	}

	page := func(w http.ResponseWriter, r *http.Request) {
		if !pageOK(w, r) {
			return
		}
		if pathIs(r, base) {
			if r.Method != http.MethodGet {
				notAllowed(w)
				return
			}
			connJSON(w, http.StatusOK, map[string]any{"accounts": svc.List(r.Context())})
			return
		}
		rest, ok := under(r, base)
		if !ok {
			connJSON(w, http.StatusNotFound, map[string]string{"error": "not-found"})
			return
		}
		id, what, _ := strings.Cut(rest, "/")
		switch what {
		case "check":
			if r.Method != http.MethodPost {
				notAllowed(w)
				return
			}
			acc, err := svc.Check(r.Context(), id)
			if err != nil {
				refusal(w, err)
				return
			}
			agent.Log("info", "cli-connections: checked", agent.F{K: "id", V: id}, agent.F{K: "state", V: acc.State})
			connJSON(w, http.StatusOK, map[string]any{"account": acc})
		case "login":
			if r.Method != http.MethodPost {
				notAllowed(w)
				return
			}
			var body struct {
				Host  string `json:"host"`
				Token string `json:"token"`
			}
			if !readSecretBody(r, &body) {
				connJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
				return
			}
			acc, err := svc.Login(r.Context(), id, body.Host, body.Token)
			if err != nil {
				refusal(w, err)
				return
			}
			agent.Log("info", "cli-connections: logged in", agent.F{K: "id", V: id}, agent.F{K: "host", V: acc.Host})
			connJSON(w, http.StatusOK, map[string]any{"account": acc})
		default:
			connJSON(w, http.StatusNotFound, map[string]string{"error": "not-found"})
		}
	}

	return []gate.Route{
		{Match: func(r *http.Request) bool { _, ok := under(r, base); return pathIs(r, base) || ok }, Handler: http.HandlerFunc(page)},
	}
}
