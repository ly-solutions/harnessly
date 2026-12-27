// Package textcut shortens texts without cutting a letter in two: a half of one is not valid UTF-8, and Postgres refuses
// the whole value.
package textcut

import "unicode/utf8"

// Bytes is s cut to at most n bytes.
func Bytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:max(n, 0)]
}

// Tail is the end of s, at most n bytes of it.
func Tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	from := len(s) - n
	for from < len(s) && !utf8.RuneStart(s[from]) {
		from++
	}
	return s[from:]
}
