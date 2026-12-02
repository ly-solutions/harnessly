package mcpconn

// connection_add with catalog: an agent connects an entry of the catalog that takes keys (an API or a local
// server of the catalog) the way the page does, with the keys from the safe. Settings that are not secrets (an
// address, a region) are given as they are; a secret field only names a secret of the safe. The entry is tried first
// (an API's check path, a local server started and its tools listed), the person confirms on the same card as a
// service of one's own, and a second connection to the same entry with the same settings is refused: the answer names
// the one there is.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/locale"
)

// CatalogAddInput is what connection_add takes for an entry of the catalog.
type CatalogAddInput struct {
	Catalog  string            `json:"catalog"`
	Name     string            `json:"name"`
	Settings map[string]string `json:"settings"`
	Keys     []CustomKey       `json:"keys"`
}

// CatalogPlan is what a yes would make: the entry, the keys put together, and the pairs the card shows.
type CatalogPlan struct {
	Entry CatalogEntry
	Name  string
	Env   map[string]string
	Pairs []Pair
	// Checked says how the try went, in words for the agent.
	Checked string
}

// ErrAlreadyConnected: the entry is connected with these settings already.
var ErrAlreadyConnected = errors.New("already-connected")

// PlanCatalog puts the keys of a catalog entry together from the settings and the safe, refuses a duplicate and tries
// the entry. Nothing is kept.
func (s *Service) PlanCatalog(ctx context.Context, in CatalogAddInput) (CatalogPlan, error) {
	entry, ok := catalogEntry(strings.TrimSpace(in.Catalog))
	if !ok {
		return CatalogPlan{}, fmt.Errorf("%w: no catalog entry %q (connections lists what is connected; the catalog ids are on Settings → Connections)", ErrBadRequest, in.Catalog)
	}
	if entry.Transport != API && entry.Transport != Stdio {
		return CatalogPlan{}, fmt.Errorf("%w: %s signs in on its page (Settings → Connections → %s): connection_add with catalog takes an entry with keys (an API or a local server)", ErrBadRequest, entry.ID, entry.Name)
	}
	field := func(name string) (EnvField, bool) {
		i := slices.IndexFunc(entry.Env, func(f EnvField) bool { return f.Name == name })
		if i < 0 {
			return EnvField{}, false
		}
		return entry.Env[i], true
	}
	given := map[string]string{}
	var pairs []Pair
	pairs = append(pairs, Pair{Name: locale.Pick("Catalog", "Каталог"), Value: entry.Name + " (" + entry.ID + ")"})
	for name, v := range in.Settings {
		name = strings.ToUpper(strings.TrimSpace(name))
		f, ok := field(name)
		if !ok {
			return CatalogPlan{}, fmt.Errorf("%w: %s has no field %s", ErrBadRequest, entry.ID, name)
		}
		if f.Secret {
			return CatalogPlan{}, fmt.Errorf("%w: %s is a secret: name its secret of the safe in keys[].safe, never the text", ErrBadRequest, name)
		}
		given[name] = strings.TrimSpace(v)
	}
	for _, k := range in.Keys {
		name := strings.ToUpper(strings.TrimSpace(k.Name))
		if _, ok := field(name); !ok {
			return CatalogPlan{}, fmt.Errorf("%w: %s has no field %s", ErrBadRequest, entry.ID, name)
		}
		safe := strings.TrimSpace(k.Safe)
		if safe == "" {
			return CatalogPlan{}, fmt.Errorf("%w: keys[].safe of %s is empty: ask for it with `harnessly secret ask %s-%s`", ErrBadRequest, name, entry.ID, strings.ToLower(name))
		}
		v, err := s.secrets.Reveal(safe)
		if err != nil || strings.TrimSpace(v) == "" {
			return CatalogPlan{}, fmt.Errorf("%w: %s is not in the safe: ask for it with `harnessly secret ask %s-%s --why …` and wait for \"ready\", or name a secret the safe has", ErrBadRequest, safe, entry.ID, strings.ToLower(name))
		}
		given[name] = strings.TrimSpace(v)
		pairs = append(pairs, Pair{Name: name, Value: locale.Pick("from the safe: ", "из сейфа: ") + safe})
	}
	env, err := envOf(entry.Env, given)
	if err != nil {
		return CatalogPlan{}, err
	}
	for _, f := range entry.Env {
		if v, ok := env[f.Name]; ok && !f.Secret {
			pairs = append(pairs, Pair{Name: f.Name, Value: v})
		}
	}
	if entry.Transport == API {
		if u, ok := filled(entry.URL, plainOf(entry.Env, env)); ok {
			pairs = append(pairs, Pair{Name: locale.Pick("Address", "Адрес"), Value: u})
		}
	}
	if srv, ok := s.sameCatalog(entry, env); ok {
		return CatalogPlan{}, fmt.Errorf("%w: %q (%s, state %s)", ErrAlreadyConnected, srv.Slug, srv.Name, srv.State)
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = entry.Name
	}
	plan := CatalogPlan{Entry: entry, Name: oneLine(name), Env: env, Pairs: pairs}
	srv := s.newKeyed(entry, AddInput{CatalogID: entry.ID, Name: plan.Name})
	switch entry.Transport {
	case API:
		if err := s.checkAPI(ctx, srv, env); err != nil {
			return CatalogPlan{}, err
		}
		plan.Checked = "the check path answered with these keys"
	case Stdio:
		tools, err := s.inspectLocal(ctx, srv, env)
		if err != nil {
			return CatalogPlan{}, err
		}
		plan.Checked = fmt.Sprintf("the server started with these keys and lists %d tools", len(tools))
	}
	return plan, nil
}

// plainOf is the settings that are not secrets.
func plainOf(fields []EnvField, env map[string]string) map[string]string {
	out := map[string]string{}
	for _, f := range fields {
		if v, ok := env[f.Name]; ok && !f.Secret {
			out[f.Name] = v
		}
	}
	return out
}

// sameCatalog finds the person's connection of the entry with the same settings (the same address of a server one
// runs oneself): a second one would be a duplicate. An entry without settings is the same whatever its keys.
func (s *Service) sameCatalog(entry CatalogEntry, env map[string]string) (Server, bool) {
	list, err := s.List()
	if err != nil {
		return Server{}, false
	}
	want := plainOf(entry.Env, env)
	for _, srv := range list {
		if srv.CatalogID != entry.ID || srv.Owner != "" {
			continue
		}
		have := map[string]string{}
		if c, err := s.readCred(srv.ID); err == nil {
			have = plainOf(entry.Env, c.Env)
		}
		same := true
		for k, v := range want {
			if !strings.EqualFold(strings.TrimRight(have[k], "/"), strings.TrimRight(v, "/")) {
				same = false
				break
			}
		}
		if same {
			return srv, true
		}
	}
	return Server{}, false
}

// SaveCatalog makes the connection a plan described, after the person's yes.
func (s *Service) SaveCatalog(ctx context.Context, plan CatalogPlan) (Server, error) {
	if srv, ok := s.sameCatalog(plan.Entry, plan.Env); ok {
		return Server{}, fmt.Errorf("%w: %q", ErrAlreadyConnected, srv.Slug)
	}
	srv, _, err := s.Add(ctx, AddInput{CatalogID: plan.Entry.ID, Name: plan.Name, Env: plan.Env})
	return srv, err
}

// catalogAdd is connection_add with catalog.
func (h *Hub) catalogAdd(ctx context.Context, in CatalogAddInput, why string, dryRun bool) map[string]any {
	plan, err := h.S.PlanCatalog(ctx, in)
	if errors.Is(err, ErrAlreadyConnected) {
		return textResult("Already connected: "+strings.TrimPrefix(err.Error(), ErrAlreadyConnected.Error()+": ")+". Use it (connections, call, api_request); nothing new was made. To change its keys the person opens it in Settings → Connections.", false)
	}
	if err != nil {
		return textResult(planWhy(err), true)
	}
	var b strings.Builder
	for _, p := range plan.Pairs {
		fmt.Fprintf(&b, "- %s: %s\n", p.Name, p.Value)
	}
	if dryRun {
		return textResult("Would make (nothing was made; "+plan.Checked+"):\n"+b.String(), false)
	}
	req := ConfirmRequest{Title: "Connect " + plan.Entry.Name, TitleRu: "Подключить " + plan.Entry.Name, Name: plan.Name, Pairs: plan.Pairs, Why: why,
		Run: func(ctx context.Context) (string, error) {
			srv, err := h.S.SaveCatalog(ctx, plan)
			if err != nil {
				return "", err
			}
			return madeLine(srv), nil
		}}
	ans, err := h.Confirm(ctx, req, h.confirmWait())
	if err != nil {
		return textResult("could not ask the person: "+err.Error(), true)
	}
	return h.answered(ans)
}
