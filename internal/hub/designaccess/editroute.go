package designaccess

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// The editor's saves of a deck or a video (<platform api>/design/{deck,video}[/...], EditRoutes)
// are the hub's when the project is recorded and in the store: the hub checks the person's role in its own tables and
// saves the edit as a revision, whether or not the machine the page runs over is on. A read of the deck's or the
// video's state stays the machine's while it is on (it knows the recordings and the exports that run there); with the
// machine off the hub reads it from the store. Everything else, and a project the store has nothing of, goes to the
// machine as before.

var editPath = regexp.MustCompile(`^/api/[A-Za-z0-9_-]+/design/((?:deck|video|scene3d|site)(?:/[a-z-]+)?)$`)

// editBodyMax caps what the hub reads of an edit (a slide's patch is the largest); a larger body goes to the machine.
const editBodyMax = 4 << 20

// editNeed is the least role an edit route takes with a method; false for a method the hub leaves to the machine.
func editNeed(route, method string) (string, bool) {
	read := method == http.MethodGet || method == http.MethodHead
	switch {
	case route == "deck" || route == "video" || route == "scene3d" ||
		route == "scene3d/model" || route == "scene3d/frame-image" || route == "scene3d/shot":
		return roleView, read
	case route == "site/props":
		// The settings everybody sees a board with: picked by whoever may comment.
		if read {
			return roleView, true
		}
		return roleComment, method == http.MethodPut
	case route == "site/comments" && read:
		return roleView, true
	case strings.HasSuffix(route, "/comments"), route == "video/scene" && (method == http.MethodPost || method == http.MethodPatch):
		return roleComment, method == http.MethodPost || method == http.MethodPatch
	default:
		return roleEdit, method == http.MethodPut || method == http.MethodPost || method == http.MethodPatch
	}
}

func (s *Service) serveEdit(w http.ResponseWriter, r *http.Request, u store.User, m store.Machine) bool {
	if !s.storeServes(m) {
		return false
	}
	match := editPath.FindStringSubmatch(strings.TrimPrefix(r.URL.EscapedPath(), "/m/"+m.ID))
	if match == nil || !EditRoutes[match[1]] {
		return false
	}
	route := match[1]
	need, ok := editNeed(route, r.Method)
	if !ok {
		return false
	}
	read := r.Method == http.MethodGet || r.Method == http.MethodHead
	// A machine that is on answers a read, unless the page asks for the store's copy (from=store) or names a foreign
	// card (the project lives in another space's store, not on the caller's machine).
	if read && s.reg != nil && s.reg.Get(m.ID) != nil && r.URL.Query().Get("from") != "store" && r.URL.Query().Get("card") == "" {
		return false
	}
	project := r.URL.Query().Get("artifact")
	card := r.URL.Query().Get("card")
	var raw []byte
	if !read {
		var err error
		raw, err = io.ReadAll(io.LimitReader(r.Body, editBodyMax+1))
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(raw), r.Body))
		if err != nil || len(raw) > editBodyMax {
			return false
		}
		var b struct {
			Artifact string `json:"artifact"`
			Card     string `json:"card"`
		}
		_ = json.Unmarshal(raw, &b)
		project = b.Artifact
		if card == "" {
			card = b.Card
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
	}
	if !projectIDRe.MatchString(project) {
		return false
	}
	ctx := r.Context()
	targetMachine := m
	foreign := false
	isCommentRoute := strings.HasSuffix(route, "/comments")
	t, err := s.read(ctx, targetMachine)
	if err != nil {
		return false
	}
	p, stored, err := t.effective(project)
	if err != nil {
		return false
	}
	if !stored && isCommentRoute && s.foreignOn() {
		var holder store.Machine
		var ok bool
		if card != "" {
			holder, ok, err = s.foreignHolder(ctx, m, u, project, card)
		} else {
			holder, ok, err = s.foreignHolderByProject(ctx, m, u, project)
		}
		if err != nil || !ok {
			return false
		}
		targetMachine = holder
		foreign = true
		t, err = s.read(ctx, targetMachine)
		if err != nil {
			return false
		}
		p, stored, err = t.effective(project)
		if err != nil || !stored {
			return false
		}
	}
	if !stored {
		return false
	}
	head, err := s.view.Head(ctx, targetMachine.SpaceID, project)
	if err != nil || head == 0 {
		return false
	}
	f, err := t.fold(p, u.Email)
	if err != nil {
		return false
	}
	role := f.Role
	if foreign {
		role = foreignRole(role)
	}
	if role == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Макета больше нет"})
		return true
	}
	if rank(role) < rank(need) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Нет доступа к проекту", "code": "no_access", "role": role})
		return true
	}
	in := r.Clone(ctx)
	in.Body = io.NopCloser(bytes.NewReader(raw))
	var rec *answerRecorder
	out := w
	if route == "site/comments" && r.Method == http.MethodPost {
		rec = &answerRecorder{ResponseWriter: w}
		out = rec
	}
	err = s.view.Edit(ctx, out, in, targetMachine.SpaceID, project, normEmail(u.Email), route)
	if err == nil && rec != nil {
		rec.flush()
		s.ringSiteMentions(t, p, targetMachine, project, normEmail(u.Email), rec, commentNoun(route))
	}
	switch {
	case errors.Is(err, ErrConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "Проект только что изменили: обновите его и повторите правку", "code": "conflict"})
	case err != nil:
		s.log.Warn("design: an edit not saved through the hub", "project", project, "route", route, "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Правка не сохранилась: попробуйте ещё раз", "code": "unavailable"})
	}
	return true
}

// forwardComment passes a new comment the hub does not save itself (a project its store has not got, a machine it
// does not serve from the store) to the machine, and rings those who should hear of it from the machine's answer
// before, only a comment the hub saved rang anybody, so a teammate's comment that went to the machine
// reached nobody. Any design: a site's board, a deck's slide, a video, a 3D scene.
func (s *Service) forwardComment(w http.ResponseWriter, r *http.Request, u store.User, m store.Machine) bool {
	if r.Method != http.MethodPost || s.forward == nil || (s.bell == nil && s.notice == nil) {
		return false
	}
	match := editPath.FindStringSubmatch(strings.TrimPrefix(r.URL.EscapedPath(), "/m/"+m.ID))
	if match == nil || !strings.HasSuffix(match[1], "/comments") {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, editBodyMax+1))
	r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(raw), r.Body))
	if err != nil || len(raw) > editBodyMax {
		return false
	}
	var b struct {
		Artifact string `json:"artifact"`
	}
	_ = json.Unmarshal(raw, &b)
	if !projectIDRe.MatchString(b.Artifact) {
		return false
	}
	rec := &answerRecorder{ResponseWriter: w}
	s.forward(rec, r, u, m)
	rec.flush()
	if rec.status != http.StatusOK {
		return true
	}
	ctx := r.Context()
	t, err := s.read(ctx, m)
	if err != nil {
		return true
	}
	p, _, err := t.effective(b.Artifact)
	if err != nil {
		return true
	}
	if p.Owner == "" && m.CreatedBy != "" {
		// A project the hub has no record of is its machine's maker's.
		if owner, err := s.db.S().UserByID(ctx, m.CreatedBy); err == nil {
			p.Owner = owner.Email
		}
	}
	s.ringSiteMentions(t, p, m, b.Artifact, normEmail(u.Email), rec, commentNoun(match[1]))
	return true
}

// commentNoun is what a notice calls the design a comment is on.
func commentNoun(route string) string {
	switch {
	case strings.HasPrefix(route, "deck"):
		return "презентации"
	case strings.HasPrefix(route, "video"):
		return "видео"
	case strings.HasPrefix(route, "scene3d"):
		return "3D-сцене"
	}
	return "макету"
}
