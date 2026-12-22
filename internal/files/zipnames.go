package files

import (
	"archive/zip"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"

	"github.com/ly-solutions/harnessly/internal/locale"
)

// The names in a zip made by Windows are in the machine's old code page, and nothing in the archive says which: CP866
// in Russia, CP437 or its cousin CP850 in the West. The bytes tell. A Russian word is a run of bytes above ASCII, while a
// Western name has one or two of them among plain letters («Käse», «café»); and half of the Russian letters are signs
// and pictures of a frame in CP437. One archive is of one machine, so its names are weighed together, and a short name
// that says nothing by itself («да.txt») is read as the others are. When all of them say nothing, the locale decides.

// zipPage is the code page of an archive's old names.
type zipPage struct{ cyrillic bool }

// utf8Name is the flag of an entry whose name is declared as UTF-8.
const utf8Name = 0x800

func zipPageOf(files []*zip.File) zipPage {
	var all nameSigns
	for _, f := range files {
		if !utf8.ValidString(f.Name) {
			s := signsOf(f.Name)
			all.cyrillic += s.cyrillic
			all.western += s.western
			all.maybeWestern += s.maybeWestern
		}
	}
	return zipPage{cyrillic: all.isCyrillic(locale.Russian())}
}

// name is an entry's name as the list shows it and a request names it. Some tools of Windows part folders with a
// backslash; left as it is, such a name was taken for unsafe and left out.
func (p zipPage) name(f *zip.File) string {
	name := f.Name
	old := !utf8.ValidString(name)
	if !old && p.cyrillic && f.Flags&utf8Name == 0 {
		// Three Russian letters may happen to be a character of UTF-8 («сон»): among names of CP866 they are what they
		// look like there.
		s := signsOf(name)
		old = s.cyrillic > 0 && s.western+s.maybeWestern == 0 && s.other == 0
	}
	if old {
		page := charmap.CodePage437
		if p.cyrillic {
			page = charmap.CodePage866
		}
		if decoded, err := page.NewDecoder().String(name); err == nil {
			name = decoded
		}
	}
	return strings.ReplaceAll(name, `\`, "/")
}

// nameSigns is what the bytes of names say of their code page.
type nameSigns struct {
	// cyrillic counts the letters of the words that read as Russian ones.
	cyrillic int
	// western weighs the letters that only a Western name has where they are, maybeWestern those that may also be a
	// Russian abbreviation beside a Latin letter («ТЗv2»).
	western, maybeWestern int
	// other counts the words above ASCII that say nothing.
	other int
}

func (s nameSigns) isCyrillic(russianLocale bool) bool {
	switch {
	case s.cyrillic > s.western+s.maybeWestern:
		return true
	case s.western > s.cyrillic:
		return false
	}
	return russianLocale
}

func asciiLetter(b byte) bool { return b|0x20 >= 'a' && b|0x20 <= 'z' }

func signsOf(name string) (s nameSigns) {
	for i := 0; i < len(name); {
		if name[i] < utf8.RuneSelf {
			i++
			continue
		}
		from := i
		for i < len(name) && name[i] >= utf8.RuneSelf {
			i++
		}
		run := name[from:i]
		before, after := from > 0 && asciiLetter(name[from-1]), i < len(name) && asciiLetter(name[i])
		if len(run) <= 2 && (before || after) {
			first, _ := cyrillicLetter(run[0])
			switch {
			case before && after,
				before && name[from-1] >= 'a' && unicode.IsUpper(first), // «café» would be «cafВ»
				strings.ContainsRune("ЪЫЬъыь", first) && !before:        // «Übung» would be «Ъbung»
				s.western += 2
			default:
				s.maybeWestern++
			}
			continue
		}
		if n := russianLetters(run); n > 0 {
			s.cyrillic += n
		} else {
			s.other++
		}
	}
	return s
}

// cyrillicLetter is a byte as a letter of CP866.
func cyrillicLetter(b byte) (rune, bool) {
	r := charmap.CodePage866.DecodeByte(b)
	return r, unicode.Is(unicode.Cyrillic, r)
}

// westernLetter is a byte as a letter of CP437; its Greek letters are mathematics, and ƒ, ª and º no part of words.
func westernLetter(b byte) (rune, bool) {
	r := charmap.CodePage437.DecodeByte(b)
	return r, unicode.Is(unicode.Latin, r) && r != 'ƒ' && r != 'ª' && r != 'º'
}

// russianLetters counts the letters of a run of bytes that reads as a Russian word in CP866 and could not as well be
// letters of a Western name; 0 otherwise.
func russianLetters(run string) int {
	word := make([]rune, 0, len(run))
	for i := range len(run) {
		r, ok := cyrillicLetter(run[i])
		if !ok {
			if r != '№' {
				return 0
			}
			continue // «Акт№5»
		}
		word = append(word, r)
	}
	vowels, shouted := 0, true
	part := 0 // letters since the last capital that follows a small letter: «ОтчётИтог» is two words
	for i, r := range word {
		small := unicode.IsLower(r)
		shouted = shouted && !small
		if i > 0 && !small && unicode.IsLower(word[i-1]) {
			if part < 2 {
				return 0
			}
			part = 0
		}
		part++
		switch unicode.ToLower(r) {
		case 'а', 'е', 'ё', 'и', 'о', 'у', 'ы', 'э', 'ю', 'я', 'є', 'ї':
			vowels++
		case 'ь':
			if i == 0 {
				return 0
			}
		case 'ъ':
			if i == 0 || i == len(word)-1 || !strings.ContainsRune("еёюя", unicode.ToLower(word[i+1])) {
				return 0
			}
		}
	}
	switch {
	case len(word) < 2, vowels == 0 && !shouted:
		return 0
	case readsWestern(run) && (len(word) < 4 || len(word) > 4*vowels):
		// «ÅÄÖ» is «ПОЩ» there, and «да» is «ñá»: too short to tell.
		return 0
	}
	return len(word)
}

// readsWestern: every byte is a letter of CP437, with no capital after a small letter.
func readsWestern(run string) bool {
	small := false
	for i := range len(run) {
		r, ok := westernLetter(run[i])
		if !ok || small && unicode.IsUpper(r) {
			return false
		}
		small = unicode.IsLower(r)
	}
	return true
}
