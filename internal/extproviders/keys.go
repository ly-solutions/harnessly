package extproviders

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
)

// The secrets of the accounts: the names the registry gives them, the server each is for, and when one goes. The safe
// may be shared by the person's machines (the hub's), so a name made here is made once: two accounts called the same on
// two machines never write over each other's key, and a key typed for another server never lies under the name an
// account that has not heard of the move still reads.

// SiteSecrets is a safe that records which server a secret is for. A safe without it keeps the values alone.
type SiteSecrets interface {
	// PutFor keeps a value together with the server of base, in one write. An address the safe cannot name as a site
	// (http in a private network) keeps the value alone.
	PutFor(name, value, base string) error
	// RevealFor reads a value for a request to base: a secret that is for other servers is refused with
	// ReasonSecretUnbound, one with none recorded is given.
	RevealFor(name, base string) (string, error)
	// Bars says whether a secret is recorded for other servers than base's.
	Bars(name, base string) bool
	// RemoveLocal forgets this machine's copy of a secret and leaves the shared one.
	RemoveLocal(name string) error
}

func (s *Service) sites() (SiteSecrets, bool) {
	x, ok := s.Secrets.(SiteSecrets)
	return x, ok
}

func (s *Service) put(name, value, base string) error {
	var err error
	if x, ok := s.sites(); ok {
		err = x.PutFor(name, value, base)
	} else {
		err = s.Secrets.Put(name, value)
	}
	if err != nil {
		return &Refusal{Reason: ReasonFailed, Err: err}
	}
	return nil
}

// Secret is the value of a secret an account names, for a request to its server. Every reader of an account's key and
// of its secret variables comes here: a secret that is for another server is refused with ReasonSecretUnbound.
func (s *Service) Secret(ref, base string) (string, error) {
	if x, ok := s.sites(); ok {
		return x.RevealFor(ref, base)
	}
	return s.Secrets.Reveal(ref)
}

func (s *Service) bars(ref, base string) bool {
	x, ok := s.sites()
	return ok && x.Bars(ref, base)
}

func (s *Service) removeLocal(ref string) {
	if x, ok := s.sites(); ok {
		_ = x.RemoveLocal(ref)
	}
}

func (s *Service) unique() bool    { return s.Unique != nil && s.Unique() }
func (s *Service) following() bool { return s.Following != nil && s.Following() }

// others says whether a secret this account made may be another account's too: the list names it, or the name is one
// that a machine of before gave to every account called so and nobody can say whether the list has it. What is not known
// is yes: a key left in the safe can be removed there, a deleted one is lost on every machine.
func (s *Service) others(p Provider, ref string) bool {
	named, known := false, true
	if s.Named != nil {
		named, known = s.Named(ref)
	}
	once := madeOnceRe.MatchString(ref)
	if p.Private {
		return named || !known || !once
	}
	return named || !known && !once
}

func (s *Service) edited() {
	if s.OnEdit != nil {
		s.OnEdit()
	}
}

// newID is the id of a new account called name. taken says which ids the registry has. Where the safe is shared, the id
// carries six random digits, so that the names of the account's secrets are its own on every machine.
func (s *Service) newID(name string, taken func(string) bool) string {
	stem := slug(name)
	if stem != "" && !s.unique() && !taken(stem) {
		return stem
	}
	if stem == "" {
		stem = "provider"
	}
	id := stem + "-" + randomHex(3)
	for taken(id) {
		id = stem + "-" + randomHex(3)
	}
	return id
}

// ownKeyRe is what follows «provider-<id>-» in the name of a secret the registry made.
var ownKeyRe = regexp.MustCompile(`^(key(-[0-9a-f]{6})?|env-.+)$`)

// madeOnceRe ends a name (or an id) with the digits that make it one of its kind.
var madeOnceRe = regexp.MustCompile(`-[0-9a-f]{6}(-key|-env-.+)?$`)

// owns says whether a secret is the registry's own (made for a value typed on the Settings screen) and so goes with
// the account; a secret that is only named stays in the safe. The name was made from the account's id here, or from its
// id in the person's list when another machine made it.
func (p Provider) owns(ref string) bool {
	if p.Origin != "" {
		return false
	}
	for _, id := range []string{p.ID, p.SharedID} {
		if id == "" {
			continue
		}
		if rest, ok := strings.CutPrefix(ref, "provider-"+id+"-"); ok && ownKeyRe.MatchString(rest) {
			return true
		}
	}
	return false
}

// nameID is the id a new secret of the account is called by.
func (p Provider) nameID() string {
	if p.SharedID != "" {
		return p.SharedID
	}
	return p.ID
}

// maxSecretName is the longest name the safe takes.
const maxSecretName = 64

func fitName(name string) string {
	if len(name) <= maxSecretName {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	return name[:maxSecretName-13] + "-" + hex.EncodeToString(sum[:6])
}

// secretName is the name a typed value goes under. have is the secret it replaces ("" for none): it keeps its name
// while the server is the same (the machines that share it read the new value at once), and is left for a new one when
// the server is another, or when the name may be another machine's (an account that is not in the person's list yet, in
// a safe the machines share) or is one the others go on reading while this machine does not follow the list. stem is «key» or «env-<name>».
func (s *Service) secretName(p Provider, stem, have string, moved bool) string {
	name := "provider-" + p.nameID() + "-" + stem
	mayBeTaken := s.unique() && (p.SharedID == "" || !s.following())
	if p.owns(have) && !moved && !mayBeTaken {
		return have
	}
	if !moved && !s.unique() {
		return fitName(name)
	}
	return fitName(name + "-" + randomHex(3))
}

// drop forgets secrets an account does not name any more. Only the registry's own ones go: a secret that was only named
// (by an agent, or by the person) is the person's and stays in the safe.
func (s *Service) drop(p Provider, refs []string) {
	for _, ref := range refs {
		if !p.owns(ref) {
			continue
		}
		switch {
		case !s.unique():
			_ = s.Secrets.Remove(ref)
		case p.SharedID != "" && !s.following():
			// This machine does not tell the others of its changes: they still use the key.
		case p.SharedID == "" && s.others(p, ref):
			// Only this machine's copy is this account's.
			s.removeLocal(ref)
		default:
			_ = s.Secrets.Remove(ref)
		}
	}
}

// unlist takes an account out of the registry's file with what the person's other machines have to hear of it: one that
// is in the person's list leaves its removal there, with the secrets that go once the list has it (shared.go). The
// answer is the secrets to drop now.
func (s *Service) unlist(body *fileBody, gone Provider) []string {
	var own []string
	for _, ref := range gone.secretRefs() {
		if gone.owns(ref) && !slices.Contains(own, ref) {
			own = append(own, ref)
		}
	}
	if gone.SharedID == "" || !s.following() {
		return own
	}
	if body.Removed == nil {
		body.Removed = map[string]Removal{}
	}
	body.Removed[gone.SharedID] = Removal{At: later(s.Store.now(), gone.UpdatedAt), Keys: own}
	return nil
}

// later is now, or the moment after prev when this machine's clock is behind the one that made the last change: a
// change always wins over the one it followed.
func later(now, prev int64) int64 { return max(now, prev+1) }

// OwnKeys are the secrets the registry itself keeps for the accounts a person added: they travel with the accounts
// (Shared), not with the person's other secrets.
func (s *Service) OwnKeys() (map[string]bool, error) {
	list, err := s.Store.List()
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, p := range list {
		for _, ref := range p.secretRefs() {
			if p.owns(ref) {
				out[ref] = true
			}
		}
	}
	return out, nil
}
