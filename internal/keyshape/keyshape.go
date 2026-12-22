// Package keyshape tells a vendor's key from a name. Settings that take the NAME of a secret refuse what looks like the
// secret itself, and never repeat it.
package keyshape

import (
	"net/url"
	"regexp"
	"strings"
)

var looking = regexp.MustCompile(`^(sk-|xai-|AIza|ghp_|gho_|ghs_|github_pat_|glpat-|xox[abprs]-|AKIA[A-Z0-9]{12}|eyJ[A-Za-z0-9_-]{16})|^[A-Za-z0-9]{32,}$`)

// Looks says that s, as a whole, looks like a key.
func Looks(s string) bool { return looking.MatchString(s) }

// InText says that s holds what looks like a key: a header with its token, a note with a key pasted into it, an address
// with a key in its path or its query, or with a password.
func InText(s string) bool {
	for _, w := range strings.Fields(s) {
		if Looks(strings.Trim(w, `"'(),;`)) {
			return true
		}
	}
	if inScript.MatchString(s) || inWord.MatchString(s) {
		return true
	}
	if !strings.Contains(s, "%") {
		return false
	}
	plain := escaped.ReplaceAllStringFunc(s, func(e string) string {
		c, err := url.PathUnescape(e)
		if err != nil {
			return e
		}
		return c
	})
	return inScript.MatchString(plain) || inWord.MatchString(plain)
}

var (
	// inScript are the vendors' keys wherever they stand: after `TOKEN=`, in quotes, in an address, and a private key. They
	// are longer than in Looks: a script has words of its own that only begin alike.
	inScript = regexp.MustCompile(`(^|[^A-Za-z0-9_-])((sk-|xai-|AIza|ghp_|gho_|ghs_|github_pat_|glpat-|xox[abprs]-)[A-Za-z0-9_-]{16,}|AKIA[A-Z0-9]{12}|eyJ[A-Za-z0-9_-]{16,})|-----BEGIN [A-Z ]*PRIVATE KEY-----`)
	longWord = regexp.MustCompile(`[A-Za-z0-9]{32,}`)
	// inWord is a key of no known vendor inside a longer word: the password (or the lone long name) of an address, and a
	// long value after `=` or `:`. A long part of an address's path is not one: gateways have account ids there.
	inWord  = regexp.MustCompile(`://[^/?#@\s:]*:[^/?#@\s]+@|://[A-Za-z0-9]{32,}@|[=:]["']?[A-Za-z0-9]{32,}($|[^A-Za-z0-9])`)
	escaped = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)
)

// InScript looks for a key in the text of a script. sure: a vendor's key or a private key. maybe: a long word that may
// be a key and may as well be a checksum.
func InScript(s string) (sure, maybe bool) { return inScript.MatchString(s), longWord.MatchString(s) }
