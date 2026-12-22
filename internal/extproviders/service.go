package extproviders

import (
	"context"
	"net/url"
	"slices"
	"strings"
)

// sameServer says whether two addresses are of one server: the same scheme and host (with its port).
func sameServer(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	return errA == nil && errB == nil && ua.Host != "" && ua.Scheme == ub.Scheme && strings.EqualFold(ua.Host, ub.Host)
}

// Service is the registry with the safe its keys live in and the client that asks a provider for its models.
type Service struct {
	// Bound says whether the person allowed a secret of their safe for a site (scheme://host[:port]): a secret that is
	// only named, by an agent or by the environment, is used for the server it was allowed for and for no other. nil:
	// no secret is.
	Bound   func(name, origin string) bool
	Store   *Store
	Secrets Secrets
	// Probe asks a provider; nil is a Prober of its own.
	Probe *Prober
	// Local looks for local model servers; nil is a Discoverer of its own.
	Local *Discoverer
	// OnChange is told after the registry changed: what happened ("created", "updated", "removed") to which provider.
	OnChange func(what string, before, after *Provider)
	// Unique: the safe is shared by the person's machines, so ids and the names of keys are made one of a kind.
	Unique func() bool
	// Following: the accounts follow the person's list in the hub (shared.go), so a removal is told to the others.
	Following func() bool
	// Named says whether an account of the person's list names a secret; known is false when the list was not read, or
	// may have changed since.
	Named func(ref string) (named, known bool)
	// OnEdit is told after the person, or an agent for them, changed an account.
	OnEdit func()
}

func (s *Service) prober() *Prober {
	if s.Probe != nil {
		return s.Probe
	}
	return &Prober{}
}

// Discover looks for the local model servers of this machine and, when custom is an address, for one there too.
func (s *Service) Discover(ctx context.Context, custom string) (LocalFound, error) {
	d := s.Local
	if d == nil {
		d = &Discoverer{}
	}
	return d.Discover(ctx, custom)
}

func (s *Service) changed(what string, before, after *Provider) {
	if s.OnChange != nil {
		s.OnChange(what, before, after)
	}
}

// ViewOf is a provider as the page sees it.
func (s *Service) ViewOf(p Provider) View {
	models := p.Models
	if models == nil {
		models = []Model{}
	}
	v := View{ID: p.ID, Name: p.Name, BaseURL: p.BaseURL, Host: p.Host(), API: p.API, Preset: p.Preset,
		HasKey: s.holds(p.KeyRef), Models: models, ModelsAt: p.ModelsAt, ClaudeCLI: p.ClaudeCLI() || p.Proxied(), Proxied: p.Proxied(),
		Group: p.Group(), Default: p.Default, Managed: p.Origin != "", Shared: p.SharedID != "" && s.following(), Env: s.envView(p.Env), Proxy: ShownProxy(p.Proxy),
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
	if !p.Texts.Empty() {
		v.Texts, v.Description = &p.Texts, Localized(p.Texts.Description)
	}
	return v
}

// List is the providers as the page sees them.
func (s *Service) List() ([]View, error) {
	list, err := s.Store.List()
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(list))
	for _, p := range list {
		out = append(out, s.ViewOf(p))
	}
	return out, nil
}

// Get is one provider as the registry keeps it.
func (s *Service) Get(id string) (Provider, error) { return s.Store.Get(id) }

// Key is the provider's key from the safe, for its own server; "" for a provider that takes none.
func (s *Service) Key(p Provider) (string, error) {
	if !s.holds(p.KeyRef) {
		return "", nil
	}
	return s.Secret(p.KeyRef, p.BaseURL)
}

// Input is the form of a new provider. Key may be empty: a local server takes none.
type Input struct {
	Name    string  `json:"name"`
	BaseURL string  `json:"baseUrl"`
	API     API     `json:"api"`
	Preset  string  `json:"preset"`
	Key     string  `json:"key"`
	Models  []Model `json:"models"`
	// Proxy is the account's own HTTP proxy ("" for none).
	Proxy string `json:"proxy"`
}

// Create adds a provider and puts its key into the safe.
func (s *Service) Create(in Input) (View, error) {
	name, err := cleanName(in.Name)
	if err != nil {
		return View{}, err
	}
	clean := CleanURL
	if in.Preset == PresetLocal {
		// A local model is on this machine or a private network, and takes no key.
		clean, in.Key = CleanLocalURL, ""
	}
	base, err := clean(in.BaseURL)
	if err != nil {
		return View{}, err
	}
	if !in.API.Valid() || in.Preset == PresetLocal && in.API == APIHiggsfield {
		return View{}, refuse(ReasonBadAPI)
	}
	if !KnownPreset(in.Preset) {
		in.Preset = ""
	}
	key, err := cleanKeyFor(in.API, in.Key)
	if err != nil {
		return View{}, err
	}
	if len(in.Models) == 0 {
		// The template knows the models of a vendor whose address lists none.
		in.Models = presetModels(in.Preset)
	}
	models, err := cleanModels(in.Models)
	if err != nil {
		return View{}, err
	}
	proxy, err := CleanProxy(in.Proxy)
	if err != nil {
		return View{}, err
	}
	var made Provider
	err = s.Store.change(func(body *fileBody) error {
		if len(body.Providers) >= MaxProviders {
			return refuse(ReasonTooMany)
		}
		// Another account of a provider the person has already: it is told apart by a number until it is given a name.
		name = freeName(body.Providers, name)
		id := s.newID(name, func(id string) bool {
			return slices.ContainsFunc(body.Providers, func(p Provider) bool { return p.ID == id })
		})
		now := s.Store.now()
		made = Provider{ID: id, Name: name, BaseURL: base, API: in.API, Preset: in.Preset, Models: models, Proxy: proxy, CreatedAt: now, UpdatedAt: now}
		if key != "" {
			made.KeyRef = "provider-" + id + "-key"
			if err := s.put(made.KeyRef, key, made.BaseURL); err != nil {
				return err
			}
		}
		body.Providers = append(body.Providers, made)
		settleDefaults(body.Providers)
		made = body.Providers[len(body.Providers)-1]
		return nil
	})
	if err != nil {
		if made.KeyRef != "" {
			_ = s.Secrets.Remove(made.KeyRef)
		}
		return View{}, err
	}
	s.changed("created", nil, &made)
	s.edited()
	return s.ViewOf(made), nil
}

// Patch changes a provider: a field left nil stays as it is. An empty Key removes the saved key.
type Patch struct {
	Name    *string  `json:"name"`
	BaseURL *string  `json:"baseUrl"`
	API     *API     `json:"api"`
	Key     *string  `json:"key"`
	Models  *[]Model `json:"models"`
	// Env, when given, is the whole list of the launch's variables: one that is not in it is removed.
	Env *[]EnvInput `json:"env"`
	// Default true makes the account the default one of its provider; false is not a change (another is made so).
	Default *bool `json:"default"`
	// Proxy, when given, is the account's own HTTP proxy ("" removes it). The page's own copy, with the password
	// hidden (ShownProxy), keeps the saved one.
	Proxy *string `json:"proxy"`
}

// Update changes a provider. A new address or kind of API drops the models taken from the old one, unless the patch
// brings its own.
func (s *Service) Update(id string, patch Patch) (View, error) {
	var before, after Provider
	// Secrets change around the write of the registry: new ones are put before it, and the ones it does not name any
	// more go after it.
	var left, made []string
	err := s.Store.change(func(body *fileBody) error {
		left = nil
		i := slices.IndexFunc(body.Providers, func(p Provider) bool { return p.ID == id })
		if i < 0 {
			return refuse(ReasonNotFound)
		}
		p := body.Providers[i]
		before = p
		// A provider of the environment is changed in the hub. Which account of a provider is the main one is the
		// person's choice here too.
		if p.Origin != "" && (patch.Name != nil || patch.BaseURL != nil || patch.API != nil || patch.Key != nil || patch.Models != nil || patch.Env != nil || patch.Proxy != nil) {
			return refuse(ReasonManaged)
		}
		moved := false
		if patch.Name != nil {
			name, err := cleanName(*patch.Name)
			if err != nil {
				return err
			}
			if slices.ContainsFunc(body.Providers, func(x Provider) bool { return x.ID != id && sameName(x.Name, name) }) {
				return refuse(ReasonNameTaken)
			}
			if name != p.Name {
				p.SharedName = ""
			}
			p.Name = name
		}
		if patch.BaseURL != nil {
			clean := CleanURL
			if p.Preset == PresetLocal {
				clean = CleanLocalURL
			}
			base, err := clean(*patch.BaseURL)
			if err != nil {
				return err
			}
			moved = moved || base != p.BaseURL
			p.BaseURL = base
		}
		if patch.API != nil {
			if !patch.API.Valid() {
				return refuse(ReasonBadAPI)
			}
			moved = moved || *patch.API != p.API
			p.API = *patch.API
		}
		if moved {
			p.Models, p.ModelsAt = []Model{}, 0
		}
		// A key is saved for one server. An address that moves to another server drops it, unless the patch brings the
		// key of the new one: the old key is never sent to a server the person did not give it to.
		elsewhere := !sameServer(before.BaseURL, p.BaseURL)
		var puts []typedValue
		if elsewhere && patch.Key == nil {
			p.KeyRef = ""
		}
		if patch.Models != nil {
			models, err := cleanModels(*patch.Models)
			if err != nil {
				return err
			}
			p.Models = models
		}
		if patch.Key != nil {
			key, err := cleanKeyFor(p.API, *patch.Key)
			if err != nil {
				return err
			}
			p.KeyRef = ""
			if key != "" {
				// A key typed here is kept under the registry's own name: a secret that was only named is not overwritten.
				p.KeyRef = s.secretName(p, "key", before.KeyRef, elsewhere)
				puts = append(puts, typedValue{p.KeyRef, key})
			}
		}
		if patch.Proxy != nil && *patch.Proxy != ShownProxy(p.Proxy) {
			proxy, err := CleanProxy(*patch.Proxy)
			if err != nil {
				return err
			}
			p.Proxy = proxy
		}
		if patch.Env != nil {
			env, err := s.applyEnv(p, *patch.Env, elsewhere)
			if err != nil {
				return err
			}
			p.Env, left = env.vars, env.left
			puts = append(puts, env.puts...)
		} else if elsewhere {
			p.Env = slices.DeleteFunc(slices.Clone(p.Env), func(v EnvVar) bool {
				if !v.Secret || !s.bars(v.Ref, p.BaseURL) {
					return false
				}
				left = append(left, v.Ref)
				return true
			})
		}
		if before.KeyRef != "" && before.KeyRef != p.KeyRef {
			left = append(left, before.KeyRef)
		}
		// The safe changes only when the whole patch is taken.
		for _, v := range puts {
			if err := s.put(v.ref, v.value, p.BaseURL); err != nil {
				return err
			}
			if !slices.Contains(before.secretRefs(), v.ref) {
				made = append(made, v.ref)
			}
		}
		p.UpdatedAt = later(s.Store.now(), before.UpdatedAt)
		if patch.Default != nil && *patch.Default {
			for j := range body.Providers {
				if body.Providers[j].Group() == p.Group() {
					body.Providers[j].Default = false
				}
			}
			p.Default = true
		}
		body.Providers[i] = p
		// An address that moved to another provider joins its accounts: every group keeps one default.
		settleDefaults(body.Providers)
		after = body.Providers[i]
		return nil
	})
	if err != nil {
		// Nothing names the new ones: the account is as it was.
		for _, ref := range made {
			_ = s.Secrets.Remove(ref)
		}
		return View{}, err
	}
	s.drop(before, slices.DeleteFunc(left, func(ref string) bool { return slices.Contains(after.secretRefs(), ref) }))
	s.changed("updated", &before, &after)
	s.edited()
	return s.ViewOf(after), nil
}

// Remove deletes a provider and its key. One that is in the person's list leaves their other machines too (shared.go).
func (s *Service) Remove(id string) error {
	var gone Provider
	var left []string
	err := s.Store.change(func(body *fileBody) error {
		i := slices.IndexFunc(body.Providers, func(p Provider) bool { return p.ID == id })
		if i < 0 {
			return refuse(ReasonNotFound)
		}
		gone = body.Providers[i]
		if gone.Origin != "" {
			return refuse(ReasonManaged)
		}
		left = s.unlist(body, gone)
		body.Providers = slices.Delete(body.Providers, i, i+1)
		// The default account is gone: the one added first among the rest of its provider takes its place.
		settleDefaults(body.Providers)
		return nil
	})
	if err != nil {
		return err
	}
	s.drop(gone, left)
	s.changed("removed", &gone, nil)
	s.edited()
	return nil
}

// Draft is a form that is not saved yet: «Проверить» before «Сохранить». With ID and no Key the saved key of that
// provider is used, so a person who edits an address need not type the key again.
type Draft struct {
	ID      string `json:"id"`
	BaseURL string `json:"baseUrl"`
	API     API    `json:"api"`
	Key     string `json:"key"`
	// Proxy is the form's proxy; the saved one of ID when it is the page's copy of it (password hidden).
	Proxy string `json:"proxy"`
}

// CheckDraft asks the address of a form for its models.
func (s *Service) CheckDraft(ctx context.Context, d Draft) (Check, error) {
	base, err := CleanURL(d.BaseURL)
	if err != nil {
		return Check{}, err
	}
	if !d.API.Valid() {
		return Check{}, refuse(ReasonBadAPI)
	}
	key, err := cleanKeyFor(d.API, d.Key)
	if err != nil {
		return Check{}, err
	}
	if key == "" && d.ID != "" {
		p, err := s.Store.Get(d.ID)
		if err != nil {
			return Check{}, err
		}
		// The saved key goes only to the server it was saved for: a form that names another server is checked without
		// it, and the person types the key again.
		if sameServer(p.BaseURL, base) {
			if key, err = s.Key(p); err != nil {
				return Check{}, &Refusal{Reason: ReasonFailed, Err: err}
			}
		}
	}
	proxy := d.Proxy
	if d.ID != "" {
		if p, err := s.Store.Get(d.ID); err == nil && proxy == ShownProxy(p.Proxy) {
			proxy = p.Proxy
		}
	}
	if proxy, err = CleanProxy(proxy); err != nil {
		return Check{}, err
	}
	return s.prober().Via(proxy).Check(ctx, base, d.API, key), nil
}

// RefreshCatalogs asks saved chat providers for their models, including local servers
// without a key. A failed or empty answer leaves the previous choices in place.
func (s *Service) RefreshCatalogs(ctx context.Context) {
	list, err := s.Store.List()
	if err != nil {
		return
	}
	for _, p := range list {
		if ctx.Err() != nil {
			return
		}
		if !p.Media() {
			_, _ = s.check(ctx, p.ID, false)
		}
	}
}

// Reach asks a saved provider for its list of models and keeps nothing: whether a chat on it would be answered. It never
// sends a message, so it costs nothing; a provider that lists no models passes (Check.Reason is CheckWrongAPI then).
func (s *Service) Reach(ctx context.Context, id string) (Check, error) {
	p, err := s.Store.Get(id)
	if err != nil {
		return Check{}, err
	}
	key, err := s.Key(p)
	if err != nil {
		return Check{}, &Refusal{Reason: ReasonFailed, Err: err}
	}
	return s.prober().Via(p.Proxy).check(ctx, p.BaseURL, p.API, key, false), nil
}

// Check asks a saved provider for its models and, when it answers, keeps them.
func (s *Service) Check(ctx context.Context, id string) (Check, error) {
	return s.check(ctx, id, true)
}

func (s *Service) check(ctx context.Context, id string, interactive bool) (Check, error) {
	p, err := s.Store.Get(id)
	if err != nil {
		return Check{}, err
	}
	key, err := s.Key(p)
	if err != nil {
		return Check{}, &Refusal{Reason: ReasonFailed, Err: err}
	}
	if !interactive && (p.Media() || p.KeyRef != "" && key == "") {
		return Check{}, nil
	}
	got := s.prober().Via(p.Proxy).check(ctx, p.BaseURL, p.API, key, interactive)
	if !got.OK || len(got.Models) == 0 {
		return got, nil
	}
	var before, after Provider
	err = s.Store.change(func(body *fileBody) error {
		i := slices.IndexFunc(body.Providers, func(x Provider) bool { return x.ID == id })
		if i < 0 {
			return refuse(ReasonNotFound)
		}
		before = body.Providers[i]
		if !sameManagedConnection(p, before) || p.Proxy != before.Proxy || p.UpdatedAt != before.UpdatedAt || p.ModelsAt != before.ModelsAt {
			after = before // The probe finished after the connection changed.
			return nil
		}
		models := MergeModels(before.Models, got.Models)
		if before.Origin != "" && len(before.ManagedModels) > 0 {
			models = offeredModels(before.ManagedModels, got.Models)
		}
		models = before.described(models)
		body.Providers[i].Models, body.Providers[i].ModelsAt = models, s.Store.now()
		after = body.Providers[i]
		return nil
	})
	// Other models are a change of the provider like one the person made: what follows the registry (the profiles the
	// chats start on) hears of it at once.
	if err == nil && !slices.EqualFunc(before.Models, after.Models, Model.Equal) {
		s.changed("updated", &before, &after)
	}
	if err == nil {
		// The page shows what is kept: the provider's list with what the person did to it.
		got.Models = after.Models
	}
	return got, nil
}

// ModelList is the models of a provider and when they were taken from it.
type ModelList struct {
	Models []Model `json:"models"`
	At     int64   `json:"at,omitempty"`
	// Check is how the refresh went, when one was made.
	Check *Check `json:"check,omitempty"`
}

// Models is the models of a provider: the kept ones, or (refresh, or none kept yet) the provider's own answer. A
// provider that does not answer leaves the kept ones.
func (s *Service) Models(ctx context.Context, id string, refresh bool) (ModelList, error) {
	p, err := s.Store.Get(id)
	if err != nil {
		return ModelList{}, err
	}
	if !refresh && p.ModelsAt != 0 {
		return ModelList{Models: p.Models, At: p.ModelsAt}, nil
	}
	got, err := s.Check(ctx, id)
	if err != nil {
		return ModelList{}, err
	}
	if p, err = s.Store.Get(id); err != nil {
		return ModelList{}, err
	}
	return ModelList{Models: p.Models, At: p.ModelsAt, Check: &got}, nil
}

// DefaultOf is the default account of the provider that p is (or was) an account of; false when it has none left.
func (s *Service) DefaultOf(p Provider) (Provider, bool) {
	list, err := s.Store.List()
	if err != nil {
		return Provider{}, false
	}
	for _, x := range list {
		if x.Default && x.Group() == p.Group() {
			return x, true
		}
	}
	return Provider{}, false
}
