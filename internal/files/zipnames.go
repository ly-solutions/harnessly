package files

import (
	"archive/zip"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/ly-solutions/harnessly/internal/locale"
)

// The names in a zip made by Windows are in the machine's old code page, and nothing in the archive says which: CP866
// in Russia, CP437 or its cousin CP850 in the West. The bytes tell. A Russian word is a run of bytes above ASCII, while a
// Western name has one or two of them among plain letters («Käse», «café»); and half of the Russian letters are signs
// and pictures of a frame in CP437. One archive is of one machine, so its names are weighed together, and a short name
// that says nothing by itself («да.txt») is read as the others are. When all of them say nothing, the locale decides.
//
// Some Russian words happen to be valid UTF-8 («резюме» is a digit of Hindi and a character of no language), and an old
// archive does not say that a name is not UTF-8. Such a name is Russian when it reads as nothing in UTF-8.

// zipPage is the code page of an archive's old names.
type zipPage struct{ cyrillic bool }

// utf8Name is the flag of an entry whose name is declared as UTF-8.
const utf8Name = 0x800

func zipPageOf(files []*zip.File) zipPage {
	var all nameSigns
	inUTF8, unlikely := false, 0
	for _, f := range files {
		s := signsOf(f.Name)
		switch {
		case !utf8.ValidString(f.Name):
			all.cyrillic += s.cyrillic
			all.western += s.western
			all.maybeWestern += s.maybeWestern
		case f.Flags&utf8Name != 0 || s == nameSigns{}:
		case !s.onlyCyrillic():
			// Its bytes are no Russian name: this program writes UTF-8 without saying so.
			inUTF8 = true
		case !readsUTF8(f.Name):
			unlikely += s.cyrillic
		}
	}
	if !inUTF8 {
		all.cyrillic += unlikely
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
		old = signsOf(name).onlyCyrillic() && !strings.ContainsFunc(name, emoji)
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

// onlyCyrillic: every word above ASCII reads as a Russian one.
func (s nameSigns) onlyCyrillic() bool {
	return s.cyrillic > 0 && s.western+s.maybeWestern == 0 && s.other == 0
}

// readsUTF8 says that a word above ASCII of a name is likely one in UTF-8: letters of one script, or a single character
// that is a word by itself.
func readsUTF8(name string) bool {
	for _, word := range strings.FieldsFunc(name, func(r rune) bool { return r < utf8.RuneSelf }) {
		if runes := []rune(word); emoji(runes[0]) || len(runes) == 1 && commonHan(runes[0]) || len(runes) > 1 && oneScript(runes) {
			return true
		}
	}
	return false
}

func oneScript(runes []rune) bool {
	for _, script := range unicode.Scripts {
		if unicode.Is(script, runes[0]) {
			return !slices.ContainsFunc(runes, func(r rune) bool {
				return !unicode.Is(script, r) || !unicode.IsLetter(r) && !unicode.IsMark(r)
			})
		}
	}
	return false
}

// commonHan is a character of everyday Chinese or Japanese: of the first level of GB 2312 or JIS X 0208. «ход» is one of
// them, «чек» and «цел» are not.
func commonHan(r rune) bool {
	in := func(e encoding.Encoding, from, to, trail byte) bool {
		b, err := e.NewEncoder().Bytes([]byte(string(r)))
		return err == nil && len(b) == 2 && b[0] >= from && b[0] <= to && b[1] >= trail
	}
	return unicode.Is(unicode.Han, r) && (in(simplifiedchinese.GBK, 0xB0, 0xD7, 0xA1) || in(japanese.ShiftJIS, 0x88, 0x98, 0x40))
}

// emoji are the pictures and arrows a phone's keyboard writes; their bytes are «ЁЯША» and «тмЕ».
func emoji(r rune) bool { return r >= 0x1F000 && r < 0x1FB00 || r >= 0x2B05 && r <= 0x2B55 }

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
