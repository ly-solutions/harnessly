package api

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// A person's connections the hub keeps (stage 3, docs/hub/sources.md «Переезд»): the list with where each
// runs, a new one, and the hub's running of it on or off. Only the owner sees and changes them; a connection of another
// person is not there for anyone else.

// connectionWire is a connection as the person's API sends it: never a secret, nor a name of one.
type connectionWire struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Managed     bool   `json:"managed"`
	SourceClass string `json:"sourceClass"`
	Auth        string `json:"auth"`
	Origin      string `json:"origin,omitempty"`
	Machine     string `json:"machine,omitempty"`
	Epoch       int64  `json:"epoch"`
	Waiting     string `json:"waiting,omitempty"`
	CreatedAt   string `json:"createdAt"`
}

func (h *Hub) mountConnections(mux *http.ServeMux) {
	if h.Sources == nil {
		return
	}
	wire := func(r *http.Request, c sources.Connection) connectionWire {
		b, _ := h.Sources.Binding(r.Context(), c.ID)
		return connectionWire{ID: c.ID, Kind: c.Kind, Name: c.Name, Managed: c.Managed, SourceClass: c.SourceClass, Auth: c.Auth.Kind,
			Origin: c.Origin, Machine: b.Machine, Epoch: b.Epoch, Waiting: b.Waiting, CreatedAt: httpx.Time(c.CreatedAt)}
	}
	mux.Handle("GET /api/connections", h.Auth.Require(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		list, err := h.Sources.OwnConnections(r.Context(), p.User.ID)
		if err != nil {
			return err
		}
		out := make([]connectionWire, 0, len(list))
		for _, c := range list {
			out = append(out, wire(r, c))
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"connections": out})
		return nil
	}))
	mux.Handle("POST /api/connections", h.Auth.Require(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		var in struct {
			Kind   string            `json:"kind"`
			Name   string            `json:"name"`
			Config map[string]string `json:"config"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
			return httpx.Invalid("body", "Некорректный запрос")
		}
		for k := range in.Config {
			if len(k) > len(sources.SafePrefix) && k[:len(sources.SafePrefix)] == sources.SafePrefix {
				return httpx.Invalid("config", "Ключи подключения кладутся в сейф, а не в настройки")
			}
		}
		c, err := h.Sources.CreateConnection(r.Context(), sources.Connection{Owner: p.User.ID, Kind: in.Kind, Name: in.Name, Config: in.Config})
		if err != nil {
			return httpx.Invalid("connection", err.Error())
		}
		httpx.WriteJSON(w, http.StatusCreated, map[string]any{"connection": wire(r, c)})
		return nil
	}))
	mux.Handle("POST /api/connections/{id}/move", h.Auth.Require(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		var in struct {
			Machine string `json:"machine"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&in); err != nil || in.Machine == "" {
			return httpx.Invalid("machine", "Назовите машину")
		}
		if _, err := h.Sources.Move(r.Context(), sources.Caller{User: p.User.ID}, r.PathValue("id"), in.Machine); err != nil {
			return err
		}
		c, err := h.Sources.Connection(r.Context(), r.PathValue("id"))
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"connection": wire(r, c)})
		return nil
	}))
	mux.Handle("POST /api/connections/{id}/managed", h.Auth.Require(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		var in struct {
			Managed bool `json:"managed"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&in); err != nil {
			return httpx.Invalid("body", "Некорректный запрос")
		}
		c, err := h.Sources.Connection(r.Context(), r.PathValue("id"))
		if err != nil || c.Owner != p.User.ID || c.Scope != sources.ScopeUser {
			return httpx.New(http.StatusNotFound, hubproto.ConnNoConnection, "Нет такого подключения")
		}
		if in.Managed {
			err = h.Sources.SetManaged(r.Context(), c.ID, true)
		} else {
			// Off is a release with no machine to run it: the binding's epoch moves on, a holder's late commit is refused,
			// and the state stays in the hub for the machine that takes it back.
			_, err = h.Sources.Release(r.Context(), sources.Caller{User: p.User.ID}, c.ID)
		}
		if err != nil {
			return err
		}
		if c, err = h.Sources.Connection(r.Context(), c.ID); err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"connection": wire(r, c)})
		return nil
	}))
}
