package dot

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

// Keep an entire content word when comparing a question with capability
// metadata. A prefix like "после" also starts "последние". Matching the
// first six runes of "возврат" would select any tool that "возвращает" data.
func catalogTerms(text string) map[string]bool {
	out := map[string]bool{}
	for _, word := range strings.FieldsFunc(strings.ToLower(strings.ReplaceAll(text, "ё", "е")), func(r rune) bool { return !unicode.IsLetter(r) }) {
		if utf8.RuneCountInString(word) < 4 {
			continue
		}
		switch word {
		case "если", "после", "когда", "есть", "получить", "получил", "было", "были", "этот", "этого", "найти", "проверить", "работает", "статус", "статуса", "номер", "дата", "данные", "ответ", "операции", "status", "with", "from", "which", "where", "when", "what", "after", "have", "this", "that", "some", "date", "data", "list", "show", "read", "search", "find":
			continue
		}
		for _, s := range []string{"иями", "ами", "ями", "ого", "ему", "иях", "ах", "ях", "ов", "ам", "ям", "ом", "ем", "ия", "ий", "ие", "а", "я", "у", "ю", "е", "ы", "и"} {
			if base, ok := strings.CutSuffix(word, s); ok && utf8.RuneCountInString(base) >= 4 {
				word = base
				break
			}
		}
		out[word] = true
	}
	return out
}

func readRelevance(terms, need map[string]bool, option ReadOption) (int, bool) {
	tool := catalogTerms(option.Tool)
	all := catalogTerms(option.Name + " " + option.Tool + " " + option.Description + " " + option.contextTerms)
	hits := func(words map[string]bool) int {
		n := 0
		for w := range words {
			if tool[w] {
				n += 2
			} else if all[w] {
				n++
			}
		}
		return n
	}
	main := hits(terms)
	score := 5*main + hits(need)
	if option.Basis == "related_event" && (score > 0 || option.Via == "connector" || option.contextTerms != "") {
		score += 5
	}
	if option.Basis == "verified_card" && score > 0 {
		score++
	}
	if option.Basis == "related_collection" && option.Via == "connector" {
		// Route only. No claims, source credit or evidence for the object.
		return 5, false
	}
	return score, main > 0
}

func rankReads(req SearchRequest, options []ReadOption) []ReadOption {
	terms := catalogTerms(req.Query)
	link := exactObjectLink(req.Query)
	if link.path != "" {
		terms = catalogTerms(link.collection + " " + link.singular)
	}
	need := catalogTerms(strings.Join(req.Need, " "))
	strong, byID := false, false
	for i := range options {
		n, direct := readRelevance(terms, need, options[i])
		if link.path != "" && options[i].ObjectArgument != "" {
			n += 25
			byID = true
		}
		options[i].score = n
		strong = strong || direct
	}
	sort.SliceStable(options, func(i, j int) bool {
		a, b := options[i], options[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if a.CheckArguments != b.CheckArguments {
			return !a.CheckArguments
		}
		if a.Connection != b.Connection {
			return a.Connection < b.Connection
		}
		return a.Tool < b.Tool
	})
	counts := map[string]int{}
	out := options[:0]
	for _, opt := range options {
		// An exact id lookup outranks a list or keyword search. Keep
		// the local room where this very link was actually found.
		if byID && opt.ObjectArgument == "" && opt.Via != "connector" {
			continue
		}
		if opt.score == 0 || strong && opt.score < 5 || counts[opt.Connection] >= 2 {
			continue
		}
		counts[opt.Connection]++
		out = append(out, opt)
		if len(out) == 8 {
			break
		}
	}
	return out
}

// Older local accounts do not have a managed server binding. Only point
// to the actual connector which delivered the matching event on this machine.
// The signed read still checks the connection and permissions at call time.
func localSearchOption(req SearchRequest, e eventbus.Event) (ReadOption, bool) {
	if e.Source != "telegram-account" || req.MachineID == "" || req.MachineID != e.Machine || !strings.HasPrefix(e.Connection, "cx") || len(e.Connection) > 80 {
		return ReadOption{}, false
	}
	for _, r := range e.Connection {
		if (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && r != '_' && r != '-' {
			return ReadOption{}, false
		}
	}
	chat := telegramSourceChat(Source{Kind: "telegram", Locator: e.Thread})
	if chat == "" {
		return ReadOption{}, false
	}
	return ReadOption{Connection: e.Connection, Tool: "search", Name: e.Source, Via: "connector", Chat: chat, Basis: "related_event", Description: "Проверь последние сообщения через harnessly connector read с этим id, search, chat и q по объекту. Чтение выполняется на этой машине."}, true
}
