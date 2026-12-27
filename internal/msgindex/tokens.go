package msgindex

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Words longer than this (hashes, encoded blobs) are not indexed; a text is indexed up to TextMax runes.
const (
	wordMax = 40
	TextMax = 16000
)

// foldRune lowercases a rune and folds ё into е; the result is always one rune, so positions in the folded text are
// positions in the original.
func foldRune(r rune) rune {
	r = unicode.ToLower(r)
	if r == 'ё' {
		return 'е'
	}
	return r
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// indexText emits the same words as Tokens(clip(text)) without allocating
// the whole folded text, a slice of spans and a set per message. Documents
// are indexed one at a time in increasing id order: the last posting tells
// whether a word was already seen in this document.
func (ix *Index) indexText(text string, id uint32) {
	var buf [wordMax * utf8.UTFMax]byte
	word := buf[:0]
	length := 0
	emit := func() {
		if length == 0 || length > wordMax {
			return
		}
		ids := ix.terms[string(word)]
		if len(ids) == 0 {
			ix.dirty = true
		} else if ids[len(ids)-1] == id {
			return
		}
		ix.terms[string(word)] = append(ids, id)
	}

	left := TextMax
	for _, r := range text {
		if left == 0 {
			break
		}
		left--
		r = foldRune(r)
		if !isWordRune(r) {
			emit()
			length, word = 0, buf[:0]
			continue
		}
		length++
		if length <= wordMax {
			word = utf8.AppendRune(word, r)
		}
	}
	emit()
}

// span is a word of a text: [from, to) in runes.
type span struct{ from, to int }

// wordsOf cuts folded runes into words.
func wordsOf(folded []rune) []span {
	var out []span
	start := -1
	for i, r := range folded {
		switch {
		case isWordRune(r) && start < 0:
			start = i
		case !isWordRune(r) && start >= 0:
			out = append(out, span{start, i})
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, span{start, len(folded)})
	}
	return out
}

func foldAll(text string) []rune {
	rs := []rune(text)
	for i, r := range rs {
		rs[i] = foldRune(r)
	}
	return rs
}

// Tokens are the distinct words of a text, folded.
func Tokens(text string) []string {
	folded := foldAll(text)
	seen := map[string]struct{}{}
	var out []string
	for _, w := range wordsOf(folded) {
		if w.to-w.from > wordMax {
			continue
		}
		word := string(folded[w.from:w.to])
		if _, ok := seen[word]; !ok {
			seen[word] = struct{}{}
			out = append(out, word)
		}
	}
	return out
}

// queryTokens are the words of a query, folded and distinct.
func queryTokens(q string) []string { return Tokens(strings.TrimSpace(q)) }
