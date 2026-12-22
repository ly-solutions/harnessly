// Package keyshape tells a vendor's key from a name. Settings that take the NAME of a secret refuse what looks like the
// secret itself, and never repeat it.
package keyshape

import (
	"regexp"
	"strings"
)

var looking = regexp.MustCompile(`^(sk-|xai-|AIza|ghp_|gho_|ghs_|github_pat_|glpat-|xox[abprs]-|AKIA[A-Z0-9]{12}|eyJ[A-Za-z0-9_-]{16})|^[A-Za-z0-9]{32,}$`)

// Looks says that s, as a whole, looks like a key.
func Looks(s string) bool { return looking.MatchString(s) }

// InText says that a word of s looks like a key: a header with its token, a note with a key pasted into it.
func InText(s string) bool {
	for _, w := range strings.Fields(s) {
		if Looks(strings.Trim(w, `"'(),;`)) {
			return true
		}
	}
	return false
}
