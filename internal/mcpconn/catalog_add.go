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
	"github.com/ly-solutions/harnessly/internal/secrets"
)

// CatalogAddInput is what connection_add takes for an entry of the catalog.
type CatalogAddInput struct {
	Catalog          string            `json:"catalog"`
	Name             string            `json:"name"`
	Settings         map[string]string `json:"settings"`
	Keys             []CustomKey       `json:"keys"`
	AnotherAccount   bool              `json:"another_account"`
	AnotherAccountOf string            `json:"another_account_of"`
	ExtraScopes      bool              `json:"extra_scopes"`
}

// CatalogPlan is what a yes would make: the entry, the keys put together, and the pairs the card shows.
type CatalogPlan struct {
	Entry            CatalogEntry
	Name             string
	Env              map[string]string
	EnvSafe          map[string]string
	Pairs            []Pair
	IsOAuth          bool
	OAuthProvider    string
	AnotherAccountOf string
	ExtraScopes      bool
	// Checked says how the try went, in words for the agent.
	Checked string
}

// ErrAlreadyConnected: the entry is connected with these settings already.
var ErrAlreadyConnected = errors.New("already-connected")

func (s *Service) resolveAnotherAccount(entry CatalogEntry, another bool, anotherOf string) (string, error) {
	ref := strings.TrimSpace(anotherOf)
	if ref != "" {
		srv, err := s.GetExact(ref)
		if err != nil {
			srv, err = s.Get(ref)
		}
		if err != nil {
			return "", fmt.Errorf("%w: existing connection %q not found", ErrBadRequest, ref)
		}
		if srv.CatalogID != entry.ID {
			return "", fmt.Errorf("%w: connection %q is %s, not %s", ErrBadRequest, ref, srv.CatalogID, entry.ID)
		}
		return srv.ID, nil
	}
	if !another {
		return "", nil
	}
	if existing, ok := s.byCatalogAny(entry.ID, ""); ok {
		return existing.ID, nil
	}
	return "", nil
}

func (s *Service) existingAccountsOf(catalogID string) []Server {
	list, err := s.List()
	if err != nil {
		return nil
	}
	var out []Server
	for _, srv := range list {
		if srv.CatalogID == catalogID && srv.Owner == "" {
			out = append(out, srv)
		}
	}
	return out
}

func wantsCatalogOAuth(entry CatalogEntry, in CatalogAddInput) bool {
	if entry.OAuth != nil && (entry.OAuth.Provider == googleProviderName || entry.OAuth.Provider == yandexProviderName) {
		return len(in.Keys) == 0 && len(in.Settings) == 0
	}
	return entry.Transport != API && entry.Transport != Stdio && entry.Auth == AuthOAuth
}

// PlanCatalog puts the keys of a catalog entry together from the settings and the safe, or prepares an OAuth sign-in
// plan (including additional accounts), refuses unintended duplicates, and tries keyed entries. Nothing is kept.
func (s *Service) PlanCatalog(ctx context.Context, in CatalogAddInput) (CatalogPlan, error) {
	entry, ok := catalogEntry(strings.TrimSpace(in.Catalog))
	if !ok {
		return CatalogPlan{}, fmt.Errorf("%w: no catalog entry %q (connections lists what is connected; the catalog ids are on Settings → Connections)", ErrBadRequest, in.Catalog)
	}
	anotherOf, err := s.resolveAnotherAccount(entry, in.AnotherAccount, in.AnotherAccountOf)
	if err != nil {
		return CatalogPlan{}, err
	}
	if wantsCatalogOAuth(entry, in) {
		existing := s.existingAccountsOf(entry.ID)
		if anotherOf == "" && len(existing) > 0 {
			acc := existing[0].Me
			if acc != "" {
				return CatalogPlan{}, fmt.Errorf("%w: %q (%s, account %s, state %s). Pass another_account: true to connect an additional account", ErrAlreadyConnected, existing[0].Slug, existing[0].Name, acc, existing[0].State)
			}
			return CatalogPlan{}, fmt.Errorf("%w: %q (%s, state %s). Pass another_account: true to connect an additional account", ErrAlreadyConnected, existing[0].Slug, existing[0].Name, existing[0].State)
		}
		provider := ""
		if entry.OAuth != nil {
			provider = entry.OAuth.Provider
			if _, ok := s.managedOAuthClient(provider); !ok {
				return CatalogPlan{}, fmt.Errorf("%w: %s needs a %s OAuth client configured on this deployment (Settings → Connections → %s)", ErrBadRequest, entry.ID, provider, entry.Name)
			}
		}
		name := strings.TrimSpace(in.Name)
		if name == "" {
			name = entry.Name
		}
		var pairs []Pair
		pairs = append(pairs, Pair{Name: locale.Pick("Service", "Сервис"), Value: entry.Name + " (" + entry.ID + ")"})
		switch provider {
		case googleProviderName:
			pairs = append(pairs, Pair{Name: locale.Pick("Sign-in", "Вход"), Value: locale.Pick("Google OAuth (account picker)", "Вход через Google (выбор аккаунта)")})
		case yandexProviderName:
			pairs = append(pairs, Pair{Name: locale.Pick("Sign-in", "Вход"), Value: locale.Pick("Yandex OAuth (account picker)", "Вход через Яндекс (выбор аккаунта)")})
		default:
			pairs = append(pairs, Pair{Name: locale.Pick("Sign-in", "Вход"), Value: "OAuth"})
		}
		if anotherOf != "" {
			var labels []string
			for _, ex := range existing {
				if ex.Me != "" {
					labels = append(labels, ex.Me)
				} else {
					labels = append(labels, ex.Name)
				}
			}
			pairs = append(pairs, Pair{Name: locale.Pick("Mode", "Режим"), Value: locale.Pick("Additional account", "Дополнительный аккаунт")})
			if len(labels) > 0 {
				pairs = append(pairs, Pair{Name: locale.Pick("Already connected", "Уже подключено"), Value: strings.Join(labels, ", ")})
			}
		}
		if strings.TrimSpace(in.Name) != "" {
			pairs = append(pairs, Pair{Name: locale.Pick("Account name", "Имя аккаунта"), Value: oneLine(name)})
		}
		return CatalogPlan{
			Entry:            entry,
			Name:             oneLine(name),
			Pairs:            pairs,
			IsOAuth:          true,
			OAuthProvider:    provider,
			AnotherAccountOf: anotherOf,
			ExtraScopes:      in.ExtraScopes,
			Checked:          "OAuth sign-in is ready: the person will sign in on the card in this chat",
		}, nil
	}
	if entry.Transport != API && entry.Transport != Stdio {
		return CatalogPlan{}, fmt.Errorf("%w: %s signs in on its page (Settings → Connections → %s): connection_add with catalog takes an OAuth entry or an entry with keys (an API or a local server)", ErrBadRequest, entry.ID, entry.Name)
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
	envSafe := map[string]string{}
	for _, k := range in.Keys {
		name := strings.ToUpper(strings.TrimSpace(k.Name))
		if _, ok := field(name); !ok {
			return CatalogPlan{}, fmt.Errorf("%w: %s has no field %s", ErrBadRequest, entry.ID, name)
		}
		safe := strings.TrimSpace(k.Safe)
		if safe == "" {
			return CatalogPlan{}, fmt.Errorf("%w: keys[].safe of %s is empty: ask for it with `harnessly secret ask %s-%s`", ErrBadRequest, name, entry.ID, strings.ToLower(name))
		}
		if secrets.IntegrationCredential(safe) {
			return CatalogPlan{}, fmt.Errorf("%w: the safe secret %q belongs to an internal integration and cannot be referenced directly", ErrBadRequest, safe)
		}
		v, err := s.secrets.Reveal(safe)
		if err != nil || strings.TrimSpace(v) == "" {
			return CatalogPlan{}, fmt.Errorf("%w: %s is not in the safe: ask for it with `harnessly secret ask %s-%s --why …` and wait for \"ready\", or name a secret the safe has", ErrBadRequest, safe, entry.ID, strings.ToLower(name))
		}
		given[name] = strings.TrimSpace(v)
		envSafe[name] = safe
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
	if anotherOf == "" {
		if srv, ok := s.sameCatalog(entry, env); ok {
			return CatalogPlan{}, fmt.Errorf("%w: %q (%s, state %s). Pass another_account: true to add an additional account", ErrAlreadyConnected, srv.Slug, srv.Name, srv.State)
		}
	} else {
		pairs = append(pairs, Pair{Name: locale.Pick("Mode", "Режим"), Value: locale.Pick("Additional account", "Дополнительный аккаунт")})
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = entry.Name
	}
	if len(envSafe) == 0 {
		envSafe = nil
	}
	plan := CatalogPlan{Entry: entry, Name: oneLine(name), Env: env, EnvSafe: envSafe, Pairs: pairs, AnotherAccountOf: anotherOf}
	srv := s.newKeyed(entry, AddInput{CatalogID: entry.ID, Name: plan.Name, AnotherAccountOf: anotherOf})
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
	if plan.AnotherAccountOf == "" {
		if srv, ok := s.sameCatalog(plan.Entry, plan.Env); ok {
			return Server{}, fmt.Errorf("%w: %q", ErrAlreadyConnected, srv.Slug)
		}
	}
	in := AddInput{CatalogID: plan.Entry.ID, Name: plan.Name, Env: plan.Env, AnotherAccountOf: plan.AnotherAccountOf}
	if plan.AnotherAccountOf != "" {
		in.CatalogID = ""
	}
	srv, _, err := s.Add(ctx, in)
	if err != nil {
		return Server{}, err
	}
	if len(plan.EnvSafe) > 0 {
		c, _ := s.readCred(srv.ID)
		if c.Env == nil {
			c.Env = plan.Env
		}
		c.EnvSafe = plan.EnvSafe
		if werr := s.writeCred(srv.ID, c); werr != nil {
			return Server{}, werr
		}
	}
	return srv, nil
}

// catalogAdd is connection_add with catalog.
func (h *Hub) catalogAdd(ctx context.Context, in CatalogAddInput, why string, dryRun bool) map[string]any {
	if _, ok := catalogEntry(strings.TrimSpace(in.Catalog)); !ok {
		if ans := h.nativeAdd(in.Catalog, in.AnotherAccount || in.AnotherAccountOf != ""); ans != nil {
			return ans
		}
	}
	plan, err := h.S.PlanCatalog(ctx, in)
	if errors.Is(err, ErrAlreadyConnected) {
		return textResult("Already connected: "+strings.TrimPrefix(err.Error(), ErrAlreadyConnected.Error()+": ")+". Use it (connections, call, api_request); nothing new was made. Pass another_account: true to add an additional account, or change keys in Settings → Connections.", false)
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
	title := "Connect " + plan.Entry.Name
	titleRu := "Подключить " + plan.Entry.Name
	if plan.AnotherAccountOf != "" {
		title = "Add another " + plan.Entry.Name + " account"
		titleRu = "Добавить аккаунт " + plan.Entry.Name
	}
	if plan.IsOAuth {
		if h.Confirm == nil {
			return textResult("OAuth sign-in requires the person's browser: ask them to open Settings → Connections → "+plan.Entry.Name+" and press Sign in.", true)
		}
		req := ConfirmRequest{
			Title:   title,
			TitleRu: titleRu,
			Name:    plan.Name,
			Pairs:   plan.Pairs,
			Why:     why,
			OAuth: &ConfirmOAuth{
				CatalogID:        plan.Entry.ID,
				Provider:         plan.OAuthProvider,
				ServiceName:      plan.Entry.Name,
				AnotherAccountOf: plan.AnotherAccountOf,
				AccountName:      strings.TrimSpace(in.Name),
				ExtraScopes:      plan.ExtraScopes,
			},
		}
		ans, err := h.Confirm(ctx, req, h.confirmWait())
		if err != nil {
			return textResult("could not ask the person: "+err.Error(), true)
		}
		return h.answered(ans)
	}
	srv, err := h.S.SaveCatalog(ctx, plan)
	if err != nil {
		return textResult(planWhy(err), true)
	}
	return textResult(MadeLine(srv), srv.State != StateOK)
}
