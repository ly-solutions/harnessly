package extproviders

import (
	"slices"

	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/secrets"
)

// SafeSecrets keeps the providers' keys in the machine's safe, each with the server it is for.
type SafeSecrets struct{ Store secrets.Provider }

var _ interface {
	Secrets
	SiteSecrets
} = SafeSecrets{}

func (s SafeSecrets) Put(name, value string) error {
	_, _, err := s.Store.Put(name, value)
	return err
}

func (s SafeSecrets) Reveal(name string) (string, error) { return s.RevealFor(name, "") }

// PutFor keeps the value and the server it is for in one write. A plain http address in a private network is no site
// the safe can name: its key is kept as before.
func (s SafeSecrets) PutFor(name, value, base string) error {
	site := secrets.Origin(OriginOf(base))
	if site == "" {
		return s.Put(name, value)
	}
	_, _, err := s.Store.PutAsked(secrets.Ask{Name: name, Origin: site}, value)
	return err
}

func (s SafeSecrets) RevealFor(name, base string) (string, error) {
	use := secrets.Use{Title: locale.Pick("model provider", "провайдер моделей"), Server: OriginOf(base)}
	values, err := s.Store.Reveal([]string{name}, use)
	if err != nil {
		if secrets.ReasonOf(err) == secrets.ReasonOriginDenied {
			return "", &Refusal{Reason: ReasonSecretUnbound, Err: err}
		}
		return "", err
	}
	return values[name], nil
}

func (s SafeSecrets) Bars(name, base string) bool {
	v, err := s.Store.Lookup(name, "")
	return err == nil && len(v.Origins) > 0 && !slices.Contains(v.Origins, secrets.Origin(OriginOf(base)))
}

func (s SafeSecrets) RemoveLocal(name string) error {
	if sf, ok := s.Store.(*secrets.Safe); ok {
		return sf.Local.Remove(name)
	}
	return s.Store.Remove(name)
}

func (s SafeSecrets) Remove(name string) error { return s.Store.Remove(name) }
func (s SafeSecrets) Has(name string) bool     { return s.Store.Has(name) }

// SafeAllows says whether the person allowed a secret of the safe for a site. The limits are read where the secret
// lives: what the person allowed on one machine counts on all of them.
func SafeAllows(store *secrets.Safe) func(name, origin string) bool {
	return func(name, origin string) bool {
		site := secrets.Origin(origin)
		if site == "" {
			return false
		}
		if v, err := store.Lookup(name, ""); err == nil {
			return slices.Contains(v.Origins, site)
		}
		// A secret some projects only may use is not told of here, but its sites count as before.
		views, err := store.List()
		if err != nil {
			return false
		}
		k := slices.IndexFunc(views, func(v secrets.View) bool { return v.Name == name })
		return k >= 0 && slices.Contains(views[k].Origins, site)
	}
}
