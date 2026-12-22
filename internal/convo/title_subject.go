package convo

import (
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/ly-solutions/harnessly/internal/attach"
	"github.com/ly-solutions/harnessly/internal/peers"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// A chat outgrows its title: it began with a login form and is now about the invoices. The title is made anew then,
// and only then. Asking a model after every turn whether the subject is still the same would cost a call a turn and
// rename the chat under the person's eyes, so three things stand before the call: enough new messages of the person
// and enough time since the title was last looked at, few messages of theirs that share a word with what the title
// stands for (counted here, for nothing), and at most subjectLooks calls in the chat's life. The model has the
// last word, and its usual one is «keep».

const (
	// subjectPrompts new messages of the person make a subject; fewer may be an aside.
	subjectPrompts = 3
	// subjectEvery is the least time between two looks at a chat's subject.
	subjectEvery = 10 * time.Minute
	// subjectLooks is how many times in its life a chat's subject is asked about.
	subjectLooks = 8
	// subjectStems is how many different words the new messages need before their subject can be told.
	subjectStems = 4
)

// watchSubject looks, at the end of a turn, whether the chat is still about what its title says, and has the title
// made anew when it is not. It never touches a title the person wrote, here or in the agent.
func (c *conv) watchSubject(now time.Time) {
	if c.d.Titler == nil || c.titling || c.deletedAt != 0 || c.rec.TitleSource != wire.TitleFromAgent || c.titles.Person ||
		c.rec.ParentID != nil || c.rec.Test || !c.autoTitles() {
		return
	}
	if c.titles.At == 0 {
		// Named by the agent, or before harnessly looked after titles: from here on it is.
		c.titled()
		return
	}
	if c.titlePrompts < subjectPrompts || c.titles.Looks >= subjectLooks ||
		c.titles.LookedAt != 0 && ms(now)-c.titles.LookedAt < subjectEvery.Milliseconds() || c.d.Spare != nil && !c.d.Spare(c.rec) {
		return
	}
	before, recent := c.personWords(c.titles.At)
	if !subjectMoved(append(before, c.rec.Title), recent) {
		return
	}
	ask := TitleAsk{Provider: c.rec.Provider, Model: c.rec.Model, Now: c.rec.Title, Recent: recent}
	c.titling = true
	c.titles.LookedAt = ms(now)
	c.titles.Looks++
	c.titled()
	titler := c.d.Titler
	c.spawn(func() any {
		t, err := titler(ask)
		if err != nil {
			c.d.Log.Warn("chat title not looked at anew", "conv", c.rec.ID, "err", err)
			return ""
		}
		return t
	}, func(r any) {
		c.titling = false
		t, _ := r.(string)
		if c.deletedAt != 0 || c.rec.TitleSource != wire.TitleFromAgent || c.titles.Person || c.rec.Title != ask.Now {
			return // named by somebody meanwhile
		}
		if c.setAgentTitle(t) {
			c.touch()
			c.flush(c.d.Clock.Now(), true)
		}
	})
}

// personWords are the person's last subjectPrompts messages up to at and the last ones after it, oldest first.
func (c *conv) personWords(at wire.Ms) (before, after []string) {
	_, entries, _ := c.fd.Snapshot(1 << 20)
	for _, e := range entries {
		if e.T != wire.EntryUser {
			continue
		}
		text := personText(e)
		switch {
		case text == "":
		case e.At <= at:
			before = append(before, text)
		default:
			after = append(after, text)
		}
	}
	return lastOf(before, subjectPrompts), lastOf(after, 2*subjectPrompts)
}

// personText is what the person wrote in a user entry: not the places attached to it, nor the messages of other agents,
// which harnessly types into the agent as it does the person's.
func personText(e wire.Entry) string { return peers.Without(attach.Strip(e.Text)) }

func lastOf(xs []string, n int) []string { return append([]string(nil), xs[max(0, len(xs)-n):]...) }

// subjectMoved: fewer than a third of the messages the person writes now have a word of the ones before. A message of
// no telling words («ok, go on») is not counted.
func subjectMoved(before, now []string) bool {
	old := stems(before)
	told, kept, words := 0, 0, map[string]bool{}
	for _, text := range now {
		fresh := stems([]string{text})
		if len(fresh) == 0 {
			continue
		}
		told++
		shared := false
		for w := range fresh {
			words[w] = true
			shared = shared || old[w]
		}
		if shared {
			kept++
		}
	}
	return told > 1 && len(words) >= subjectStems && kept*3 < told
}

// commonWords say nothing of a subject; they are written as stems leaves them.
var commonWords = func() map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(`about after again also another because before check could does doing done each error every file files
		first from have into just know like look make maybe more need next only other please same should show some still
		sure than that their them then there these they thing think this those update using want what when where which
		while will with work would yeah your
		больше будет было быть вообще вроде всего вопрос давай делай добавь другой есть ещё если забудь зачем здесь
		исправь какие какой когда которые которых лучше между меня можешь можно может надо нужно нужен один опять очень
		ошибка почему поправь после посмотри потом почини привет проверь просто работает работа сделай сейчас скажи
		сначала снова спасибо также такой твой тебе теперь тогда тоже только файл хорошо хочу чтобы через этого этой
		этом этот`) {
		out[stem(w)] = true
	}
	return out
}()

// stem is a word without its ending, roughly and for any language that has endings: its first five letters.
func stem(w string) string {
	r := []rune(w)
	return string(r[:min(len(r), 5)])
}

// stems are the words of texts that may name a subject: of four letters or more, by their stems; a letter of a script
// that writes no spaces between words counts by itself.
func stems(texts []string) map[string]bool {
	out := map[string]bool{}
	for _, text := range texts {
		for _, w := range strings.FieldsFunc(strings.ToLower(cutRunes(text, 2000)), func(r rune) bool { return !unicode.IsLetter(r) }) {
			var plain []rune
			for _, r := range w {
				if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) {
					out[string(r)] = true
				} else {
					plain = append(plain, r)
				}
			}
			if s := stem(string(plain)); len(plain) >= 4 && !commonWords[s] {
				out[s] = true
			}
		}
	}
	return out
}

func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// --- the rule ---

const (
	ruleTitleMax = 60
	// ruleSentenceMin: a first sentence shorter than this («Есть задача.») is no title by itself.
	ruleSentenceMin = 12
)

var (
	greetingRE = regexp.MustCompile(`(?i)^(?:привет(?:ствую|ик)?|здравствуй(?:те)?|добр(?:ый|ое|ой)\s+(?:день|вечер|утро|ночи)|hi|hello|hey|good\s+(?:morning|afternoon|evening))` +
		`(?:\s+(?:всем|там|there|all|everyone|team))?(?:[\s,.!)—–-]+|$)`)
	urlRE      = regexp.MustCompile(`https?://(?:www\.)?([^\s/)>\]]+)[^\s)>\]]*`)
	markRE     = regexp.MustCompile(`^(?:[#>*+•-]+|\d+[.)])\s+`)
	sentenceRE = regexp.MustCompile(`[.!?…](?:\s|$)`)
)

// ruleTitle names a chat by its first message with no model asked: its first sentence that says something, without the
// greeting before it, the markup and the code, a link by its host, cut at a word. It is what the chat is called until
// a better title comes, and for good when none does.
func ruleTitle(text string) string {
	fence := false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") {
			fence = !fence
			continue
		}
		if fence {
			continue
		}
		line = strings.TrimSpace(markRE.ReplaceAllString(line, ""))
		line = strings.ReplaceAll(strings.ReplaceAll(line, "**", ""), "`", "")
		line = urlRE.ReplaceAllString(line, "$1")
		if rest := greetingRE.ReplaceAllString(line, ""); rest != line {
			line = upperFirst(strings.TrimSpace(rest))
		}
		if !strings.ContainsFunc(line, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
			continue
		}
		return cutAtWord(firstSentence(line), ruleTitleMax)
	}
	return titleOf(text)
}

func upperFirst(s string) string {
	for i, r := range s {
		return string(unicode.ToUpper(r)) + s[i+len(string(r)):]
	}
	return s
}

// firstSentence is line up to the end of the first sentence long enough to be a title, without its full stop.
func firstSentence(line string) string {
	for _, m := range sentenceRE.FindAllStringIndex(line, -1) {
		if len([]rune(line[:m[0]])) >= ruleSentenceMin {
			end := m[0]
			if line[m[0]] == '?' {
				end++
			}
			return line[:end]
		}
	}
	return strings.TrimRight(line, ". ")
}

// cutAtWord is s of at most n characters, cut after a whole word.
func cutAtWord(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := n - 1
	for i := cut; i > n/2; i-- {
		if unicode.IsSpace(r[i]) {
			cut = i
			break
		}
	}
	return strings.TrimRightFunc(string(r[:cut]), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsPunct(r) }) + "…"
}
