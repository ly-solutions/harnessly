package design

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/wire"
)

const briefTitleMaxRunes = 48

var (
	briefLeadPunct = regexp.MustCompile(`^[\s,.:;!?—–\-/]+`)
	briefTrailWord = map[string]bool{
		"и": true, "а": true, "но": true, "в": true, "во": true, "на": true, "с": true, "со": true,
		"к": true, "ко": true, "о": true, "об": true, "про": true, "для": true, "по": true, "от": true,
		"из": true, "у": true, "за": true, "под": true, "над": true, "при": true, "без": true, "до": true,
		"and": true, "or": true, "the": true, "a": true, "an": true, "of": true, "for": true,
		"to": true, "in": true, "on": true, "with": true, "about": true, "from": true, "by": true,
	}
	// Ordered longest-first so multi-word phrases match before single words.
	briefFillerRe = regexp.MustCompile(`(?i)^(?:` +
		`добрый\s+день|добрый\s+вечер|доброе\s+утро|нам\s+надо|нам\s+нужно|мне\s+надо|мне\s+нужно|` +
		`а\s+ещё|а\s+еще|помоги\s+пожалуйста|сделай\s+пожалуйста|` +
		`привет|здравствуйте|здравствуй|хай|слушай|смотри|короче|плиз|пожалуйста|` +
		`можешь|помоги|надо|нужно|хочу|давай|сделай|сделать|нарисуй|нарисовать|` +
		`создай|создать|собери|собрать|набросай|набросать|подготовь|подготовить|` +
		`мне|нам|просто|быстро|быстренько|тут|ещё|еще|` +
		`could\s+you|would\s+you|can\s+you|help\s+me|make\s+me|i\s+need|i\s+want|we\s+need|let'?s|` +
		`hello|hey|hi|please|make|create|build|design|draw|generate|prepare|a|an|the` +
		`)(?:[\s,.:;!?—–\-]+|$)`)
)

// TitleFromBrief builds a short, readable project title from the person's first prompt when no LLM title is available.
// It strips conversational greetings and filler verbs and cuts on a word boundary instead of mid-word.
func TitleFromBrief(brief string, kind wire.DesignKind) string {
	s := normalizeBriefLine(brief)
	if s == "" {
		return defaultKindTitle(kind)
	}
	// Take the first sentence if it is already substantial.
	for _, sep := range []string{". ", "! ", "? "} {
		if idx := strings.Index(s, sep); idx >= 0 {
			head := strings.TrimSpace(s[:idx])
			if utf8.RuneCountInString(head) >= 12 {
				s = head
				break
			}
		}
	}
	// Strip leading greetings and request filler while keeping non-empty content.
	for range 8 {
		trimmed := briefLeadPunct.ReplaceAllString(s, "")
		loc := briefFillerRe.FindStringIndex(trimmed)
		if loc == nil {
			s = trimmed
			break
		}
		rest := briefLeadPunct.ReplaceAllString(trimmed[loc[1]:], "")
		if rest == "" {
			s = trimmed
			break
		}
		s = rest
	}
	s = strings.TrimRight(s, " \t.,:;!?…—–-")
	s = cutWordBoundary(s, briefTitleMaxRunes)
	if s == "" {
		return defaultKindTitle(kind)
	}
	return upperFirst(s)
}

// IsBriefDerivedTitle reports whether title is empty or looks like an automatic cut/cleanup of brief (rather than an
// explicit custom project name typed by the person).
func IsBriefDerivedTitle(title, brief string, kind wire.DesignKind) bool {
	t := normalizeBriefLine(title)
	if t == "" {
		return true
	}
	b := normalizeBriefLine(brief)
	if b == "" {
		return false
	}
	raw := strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(t, "..."), "…"))
	if raw != "" && strings.HasPrefix(strings.ToLower(b), strings.ToLower(raw)) {
		return true
	}
	return strings.EqualFold(t, normalizeBriefLine(TitleFromBrief(brief, kind)))
}

func normalizeBriefLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(spaceRun.ReplaceAllString(titleControls.ReplaceAllString(s, " "), " "))
}

func cutWordBoundary(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return trimTrailingStopWord(string(r))
	}
	cut := r[:maxRunes]
	// Cut at the last whitespace if it leaves a reasonable prefix.
	lastSpace := -1
	for i := len(cut) - 1; i >= maxRunes/3; i-- {
		if unicode.IsSpace(cut[i]) {
			lastSpace = i
			break
		}
	}
	if lastSpace > 0 {
		cut = cut[:lastSpace]
	}
	return trimTrailingStopWord(strings.TrimRight(string(cut), " \t.,:;!?…—–-"))
}

func trimTrailingStopWord(s string) string {
	words := strings.Fields(s)
	for len(words) > 1 && briefTrailWord[strings.ToLower(words[len(words)-1])] {
		words = words[:len(words)-1]
	}
	return strings.Join(words, " ")
}

func upperFirst(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError && size == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[size:]
}

func defaultKindTitle(kind wire.DesignKind) string {
	switch kind {
	case wire.DesignSlides:
		return locale.Pick("Presentation", "Презентация")
	case wire.DesignVideo:
		return locale.Pick("Video", "Видео")
	case wire.DesignScene3D:
		return locale.Pick("3D scene", "3D-сцена")
	default:
		return locale.Pick("Design", "Дизайн")
	}
}
