package extproviders

import (
	"cmp"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// A provider of the environment (docs/hub/environment.md, «Model providers»): the organization writes it once in the
// hub and every machine of the audience has it, beside the accounts the person added by hand. Its source never holds a
// secret: the key and the secret variables are named, by the name of a secret of the person's safe or by a reference
// to a secret the organization keeps on the safe's server (vault:<path>#<key>). The person cannot change or remove
// such a provider on the machine; it leaves with its item.

// Reasons of a refusal about a provider of the environment.
const (
	// ReasonManaged: the provider is the environment's and is changed in the hub, not on the machine.
	ReasonManaged = "managed"
	// ReasonBadSecretRef: a secret is named by neither a name of the safe nor a vault: reference.
	ReasonBadSecretRef = "bad-secret-ref"
	// ReasonSecretUnbound: a secret of the safe that is named was not allowed by the person for this server, or is the
	// organization's and not an agent's to name.
	ReasonSecretUnbound = "secret-unbound"
	// ReasonSecretInSource: a variable that is a credential by its name was given a value instead of a reference.
	ReasonSecretInSource = "secret-in-source"
	// ReasonBadText: a title or a description is too long or not one line.
	ReasonBadText = "bad-text"
)

// MaxManagedModels is how many models a source may list.
const MaxManagedModels = 64

// ManagedSource is the source of an environment item of kind provider, as the hub keeps it and the machine reads it.
type ManagedSource struct {
	API     API    `json:"api"`
	BaseURL string `json:"baseUrl"`
	// Preset is the known provider the form was started from; "" for an address typed by hand.
	Preset string `json:"preset,omitempty"`
	// Models are the models offered; none: the machine asks the provider.
	Models []string `json:"models,omitempty"`
	// Key names the secret with the provider's key; "" for a provider that takes none.
	Key string `json:"key,omitempty"`
	// Env are the plain variables of a launch, NAME=value.
	Env []string `json:"env,omitempty"`
	// SecretEnv are the secret variables of a launch, NAME=<the secret's name or reference>.
	SecretEnv []string `json:"secretEnv,omitempty"`

	// The rest came later (hubproto.FeatureEnvProvidersV2): a machine that does not know it gets the source without it.

	// ModelInfo describes models of Models: labels, windows, efforts, prices. What is said here stands over what the
	// provider answers.
	ModelInfo []hubproto.ModelInfo `json:"modelInfo,omitempty"`
	// DefaultModel is the model that comes first; "" is the first of the list.
	DefaultModel string `json:"defaultModel,omitempty"`
	// Texts are the provider's title and description in both languages; the title stands for the item's name.
	Texts Texts `json:"texts,omitzero"`
	// Order is the place among the installation's providers, from 1; 0 for any other source.
	Order int `json:"order,omitempty"`
}

// First is the source as a machine of the first version reads it: without what came later, and without a template that
// only the installation has, which such a machine would refuse.
func (m ManagedSource) First() ManagedSource {
	m.ModelInfo, m.DefaultModel, m.Texts, m.Order = nil, "", Texts{}, 0
	if !BuiltinPreset(m.Preset) {
		m.Preset = ""
	}
	return m
}

var (
	safeNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	vaultRefRe = regexp.MustCompile(`^vault:[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*(#[A-Za-z0-9._-]{1,128})?$`)
)

// redirecting are the variables that send a launch's requests, and so its key and token, somewhere else than the
// provider's address, or take away the check of who answers: a source that is not typed by the person on their own
// screen (an item of the environment, an account an agent writes) cannot set them. The address is the source's
// baseUrl, and the secrets are bound to that server.
var redirecting = []string{
	"ANTHROPIC_BEDROCK_BASE_URL", "ANTHROPIC_VERTEX_BASE_URL", "ANTHROPIC_FOUNDRY_BASE_URL", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX",
	"CLAUDE_CODE_USE_FOUNDRY", "OPENAI_BASE_URL", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "NODE_TLS_REJECT_UNAUTHORIZED",
	"NODE_USE_ENV_PROXY", "GLOBAL_AGENT_HTTP_PROXY", "GLOBAL_AGENT_HTTPS_PROXY",
}

// redirects says whether a variable of a source would send the launch to another server than base.
func redirects(name, value, base string) bool {
	up := strings.ToUpper(name)
	if up == "ANTHROPIC_BASE_URL" {
		// The same server by another path is the provider still; another server is not.
		return !sameServer(value, base)
	}
	return slices.Contains(redirecting, up)
}

// SharedRef says whether a secret is named by a reference to the safe's server, not by a name of the person's safe.
func SharedRef(ref string) bool { return strings.HasPrefix(ref, "vault:") }

// ValidSecretRef says whether s names a secret: a name of the safe, or vault:<path>#<key>.
func ValidSecretRef(s string) bool {
	if SharedRef(s) {
		return len(s) <= 640 && vaultRefRe.MatchString(s) && !slices.ContainsFunc(strings.Split(strings.TrimPrefix(strings.SplitN(s, "#", 2)[0], "vault:"), "/"),
			func(seg string) bool { return seg == "." || seg == ".." })
	}
	return safeNameRe.MatchString(s)
}

// ParseManagedSource reads and checks a source. The answer is in the canonical form: trimmed, without repeats.
func ParseManagedSource(raw json.RawMessage) (ManagedSource, error) {
	var src ManagedSource
	if err := json.Unmarshal(raw, &src); err != nil {
		return ManagedSource{}, refuse(ReasonFailed)
	}
	return src.Clean()
}

// Clean checks a source and returns it in the canonical form.
func (m ManagedSource) Clean() (ManagedSource, error) {
	if !m.API.Valid() {
		return ManagedSource{}, refuse(ReasonBadAPI)
	}
	base, err := CleanURL(m.BaseURL)
	if err != nil {
		return ManagedSource{}, err
	}
	// Whether there is such a template is the caller's to say (KnownPreset): the machine keeps an account whose template
	// the installation took away.
	if !wellFormedPreset(m.Preset) {
		return ManagedSource{}, refuse(ReasonBadPreset)
	}
	if m.Order < 0 {
		return ManagedSource{}, refuse(ReasonFailed)
	}
	if !m.Texts.Title.Fits(hubproto.MaxTitle) || !m.Texts.Description.Fits(hubproto.MaxDescription) {
		return ManagedSource{}, refuse(ReasonBadText)
	}
	out := ManagedSource{API: m.API, BaseURL: base, Preset: m.Preset, Texts: m.Texts, Order: m.Order}
	models, err := cleanOffer(m.Models, m.ModelInfo, m.DefaultModel)
	if err != nil {
		return ManagedSource{}, err
	}
	out.Models, out.ModelInfo, out.DefaultModel = models.ids, models.info, models.first
	if out.Key = strings.TrimSpace(m.Key); out.Key != "" && !ValidSecretRef(out.Key) {
		return ManagedSource{}, refuse(ReasonBadSecretRef)
	}
	if len(m.Env)+len(m.SecretEnv) > MaxEnv {
		return ManagedSource{}, refuse(ReasonBadEnv)
	}
	seen := map[string]bool{}
	pair := func(line string) (string, string, error) {
		name, value, ok := strings.Cut(line, "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !ok || !envName.MatchString(name) || seen[name] || value == "" || len(value) > MaxEnvValue || strings.ContainsAny(value, "\r\n\x00") {
			return "", "", refuse(ReasonBadEnv)
		}
		if EnvReserved(name) {
			return "", "", refuse(ReasonEnvReserved)
		}
		seen[name] = true
		return name, value, nil
	}
	for _, line := range m.Env {
		name, value, err := pair(line)
		if err != nil {
			return ManagedSource{}, err
		}
		if EnvAlwaysSecret(name) {
			return ManagedSource{}, refuse(ReasonSecretInSource)
		}
		if redirects(name, value, base) {
			return ManagedSource{}, refuse(ReasonEnvReserved)
		}
		out.Env = append(out.Env, name+"="+value)
	}
	for _, line := range m.SecretEnv {
		name, ref, err := pair(line)
		if err != nil {
			return ManagedSource{}, err
		}
		if !ValidSecretRef(ref) {
			return ManagedSource{}, refuse(ReasonBadSecretRef)
		}
		if redirects(name, "", base) {
			return ManagedSource{}, refuse(ReasonEnvReserved)
		}
		out.SecretEnv = append(out.SecretEnv, name+"="+ref)
	}
	return out, nil
}

// SecretRefs are the secrets a source names, each once, in the order they are named.
func (m ManagedSource) SecretRefs() []string {
	out := []string{}
	add := func(ref string) {
		if ref != "" && !slices.Contains(out, ref) {
			out = append(out, ref)
		}
	}
	add(m.Key)
	for _, line := range m.SecretEnv {
		_, ref, _ := strings.Cut(line, "=")
		add(ref)
	}
	return out
}

// managedID is the registry id of an environment item's provider.
func managedID(origin string) string {
	return "env-" + strings.Trim(notSlug.ReplaceAllString(strings.ToLower(origin), "-"), "-")
}

// provider is the registry's record of a source.
func (m ManagedSource) provider(origin, name string) Provider {
	p := Provider{ID: managedID(origin), Origin: origin, Name: name, BaseURL: m.BaseURL, API: m.API, Preset: m.Preset, KeyRef: m.Key,
		Models: []Model{}, ManagedInfo: m.ModelInfo, ManagedDefault: m.DefaultModel, Texts: m.Texts, ManagedOrder: m.Order}
	for _, id := range m.Models {
		p.Models = append(p.Models, Model{ID: id})
	}
	p.Models = p.described(p.Models)
	for _, line := range m.Env {
		n, v, _ := strings.Cut(line, "=")
		p.Env = append(p.Env, EnvVar{Name: n, Value: v})
	}
	for _, line := range m.SecretEnv {
		n, ref, _ := strings.Cut(line, "=")
		p.Env = append(p.Env, EnvVar{Name: n, Secret: true, Ref: ref})
	}
	return p
}

// Only capabilities learned from the same connection can describe the models of the new declaration.
func sameManagedConnection(have, want Provider) bool {
	return have.Origin == want.Origin && have.BaseURL == want.BaseURL && have.API == want.API && have.Preset == want.Preset &&
		have.KeyRef == want.KeyRef && slices.Equal(have.Env, want.Env)
}

// offeredModels keeps the declaration's IDs and order, enriching only the models the provider described.
func offeredModels(ids []string, catalog []Model) []Model {
	byID := make(map[string]Model, len(catalog))
	for _, model := range catalog {
		byID[model.ID] = model
	}
	out := make([]Model, 0, len(ids))
	for _, id := range ids {
		model, ok := byID[id]
		if !ok {
			model = Model{ID: id}
		}
		out = append(out, model)
	}
	return out
}

// described puts what the item says of its models over a list: the labels, windows, efforts and prices, and the default
// model first. What the item does not say stays as it is.
func (p Provider) described(models []Model) []Model {
	if len(p.ManagedInfo) == 0 && p.ManagedDefault == "" {
		return models
	}
	out := slices.Clone(models)
	for i := range out {
		k := slices.IndexFunc(p.ManagedInfo, func(m hubproto.ModelInfo) bool { return m.ID == out[i].ID })
		if k < 0 {
			continue
		}
		said, m := p.ManagedInfo[k], &out[i]
		if said.Label != "" {
			m.Label = said.Label
		}
		if said.Window > 0 {
			m.Window = said.Window
		}
		if said.EffortKnown {
			m.Efforts, m.EffortKnown, m.DefaultEffort = slices.Clone(said.Efforts), true, said.DefaultEffort
		}
		if said.InPrice > 0 || said.OutPrice > 0 {
			m.InPrice, m.OutPrice = said.InPrice, said.OutPrice
		}
	}
	if p.ManagedDefault == "" {
		return out
	}
	// The default model is offered also when the provider does not list it: the declaration's word is the last one.
	first := Model{ID: p.ManagedDefault}
	if i := slices.IndexFunc(out, func(m Model) bool { return m.ID == first.ID }); i >= 0 {
		first = out[i]
		out = slices.Delete(out, i, i+1)
	} else if len(out) >= MaxModels {
		out = out[:MaxModels-1]
	}
	return slices.Insert(out, 0, first)
}

// undescribed is what the provider itself said of the models of a record whose item says other things of them now: a
// model the old item described is left with its id alone until the provider is asked again.
func undescribed(have, want Provider) []Model {
	out := slices.Clone(have.Models)
	for i := range out {
		said := func(p Provider) hubproto.ModelInfo {
			if k := slices.IndexFunc(p.ManagedInfo, func(m hubproto.ModelInfo) bool { return m.ID == out[i].ID }); k >= 0 {
				return p.ManagedInfo[k]
			}
			return hubproto.ModelInfo{ID: out[i].ID}
		}
		if !said(have).Equal(said(want)) && !said(have).Equal(hubproto.ModelInfo{ID: out[i].ID}) {
			out[i] = Model{ID: out[i].ID}
		}
	}
	return out
}

// OriginOf is the site of a provider's address as the safe binds a secret to it: scheme://host[:port].
func OriginOf(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// allowed says whether the person allowed a secret of their safe for the server of base.
func (s *Service) allowed(name, base string) bool {
	origin := OriginOf(base)
	return origin != "" && s.Bound != nil && s.Secrets.Has(name) && s.Bound(name, origin)
}

// withoutWaiting takes out of a record the secrets of the person's safe that are not allowed for its server yet, and
// says which: such a provider is kept without them, so that nothing goes to a server the person did not allow it for.
func (s *Service) withoutWaiting(p Provider) (Provider, []string) {
	var waiting []string
	wait := func(ref string) bool {
		if ref == "" || SharedRef(ref) || s.allowed(ref, p.BaseURL) {
			return false
		}
		if !slices.Contains(waiting, ref) {
			waiting = append(waiting, ref)
		}
		return true
	}
	if wait(p.KeyRef) {
		p.KeyRef = ""
	}
	p.Env = slices.DeleteFunc(slices.Clone(p.Env), func(v EnvVar) bool { return v.Secret && wait(v.Ref) })
	return p, waiting
}

// Waiting are the secrets of the person's safe a source names that the person has not put there or not allowed for its
// server yet.
func (s *Service) Waiting(src ManagedSource) []string {
	_, waiting := s.withoutWaiting(src.provider("", ""))
	return waiting
}

// HasManaged says whether the registry has the provider of an environment item.
func (s *Service) HasManaged(origin string) bool {
	_, err := s.Store.Get(managedID(origin))
	return err == nil
}

// ApplyManaged puts the provider of an environment item into the registry, or brings it in line with the item. The
// name is the title the source gives it in the runtime's language, else the item's; when a person's account is called so already, the environment's one gets the next free name.
// changed is false when the registry had it as it is. waiting are the secrets of the person's safe the source names
// that the person has not allowed for this server (or does not have): the provider is kept without them until they do.
func (s *Service) ApplyManaged(origin, name string, src ManagedSource) (bool, []string, error) {
	src, err := src.Clean()
	if err != nil {
		return false, nil, err
	}
	if title := Localized(src.Texts.Title); title != "" {
		name = title
	}
	name, err = cleanName(name)
	if err != nil {
		return false, nil, err
	}
	want, waiting := s.withoutWaiting(src.provider(origin, name))
	want.ManagedModels = src.Models
	var before *Provider
	var after Provider
	changed := false
	err = s.Store.change(func(body *fileBody) error {
		i := slices.IndexFunc(body.Providers, func(p Provider) bool { return p.ID == want.ID })
		others := slices.DeleteFunc(slices.Clone(body.Providers), func(p Provider) bool { return p.ID == want.ID })
		want.Name = freeName(others, name)
		now := s.Store.now()
		if i < 0 {
			if len(body.Providers) >= MaxProviders {
				return refuse(ReasonTooMany)
			}
			want.CreatedAt, want.UpdatedAt = now, now
			body.Providers = append(body.Providers, want)
			i = len(body.Providers) - 1
		} else {
			have := body.Providers[i]
			if sameManagedConnection(have, want) {
				sameInfo := slices.EqualFunc(have.ManagedInfo, want.ManagedInfo, hubproto.ModelInfo.Equal) && have.ManagedDefault == want.ManagedDefault
				sameList := slices.Equal(have.ManagedModels, want.ManagedModels)
				catalog := have.Models
				if !sameInfo {
					catalog = undescribed(have, want)
				}
				switch {
				case len(want.ManagedModels) > 0:
					want.Models = want.described(offeredModels(want.ManagedModels, catalog))
				case sameList:
					want.Models = want.described(catalog)
				}
				if sameList && sameInfo {
					want.ModelsAt = have.ModelsAt
					if have.Name == want.Name && have.Texts == want.Texts && have.ManagedOrder == want.ManagedOrder && slices.EqualFunc(have.Models, want.Models, Model.Equal) {
						return nil
					}
				}
			}
			before = &have
			want.CreatedAt, want.UpdatedAt, want.Default = have.CreatedAt, later(now, have.UpdatedAt), have.Default
			if hubproto.IsInstallationItem(origin) && have.Group() != want.Group() {
				// Among the accounts of another provider it is a new one: it does not take the place of the person's.
				want.Default = false
			}
			body.Providers[i] = want
		}
		placeManaged(body.Providers)
		settleDefaults(body.Providers)
		i = slices.IndexFunc(body.Providers, func(p Provider) bool { return p.ID == want.ID })
		after, changed = body.Providers[i], true
		return nil
	})
	if err != nil || !changed {
		return false, waiting, err
	}
	what := "created"
	if before != nil {
		what = "updated"
	}
	s.changed(what, before, &after)
	return true, waiting, nil
}

// placeManaged puts the installation's providers in their order among the places they take: the person's own accounts
// and an organization's stay where they are.
func placeManaged(list []Provider) {
	var places []int
	var placed []Provider
	for i, p := range list {
		if p.ManagedOrder > 0 {
			places, placed = append(places, i), append(placed, p)
		}
	}
	slices.SortStableFunc(placed, func(a, b Provider) int { return cmp.Compare(a.ManagedOrder, b.ManagedOrder) })
	for k, i := range places {
		list[i] = placed[k]
	}
}

// PruneManaged takes off the providers of the environment whose items are not in keep and says which went. Their
// secrets are not the registry's to remove: they are the person's own, or the organization's.
func (s *Service) PruneManaged(keep []string) ([]string, error) {
	var gone []Provider
	err := s.Store.change(func(body *fileBody) error {
		body.Providers = slices.DeleteFunc(body.Providers, func(p Provider) bool {
			if p.Origin == "" || slices.Contains(keep, p.Origin) {
				return false
			}
			gone = append(gone, p)
			return true
		})
		if len(gone) > 0 {
			settleDefaults(body.Providers)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(gone))
	for i := range gone {
		ids = append(ids, gone[i].Origin)
		s.changed("removed", &gone[i], nil)
	}
	return ids, nil
}

// holds says whether a secret a provider names can be told to be there: a name of the safe is looked up, a reference
// to the server is taken on trust (it is read when a launch needs it).
func (s *Service) holds(ref string) bool {
	return ref != "" && (SharedRef(ref) || s.Secrets.Has(ref))
}
