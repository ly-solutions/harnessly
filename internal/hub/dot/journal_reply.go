package dot

import (
	"slices"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

type journalMatch struct {
	event  eventbus.Event
	parent string
}

// Scope message numbers to their producer, machine, connection and topic.
// Older envelopes carry an external id but do not have a msg fact yet.
type journalKey struct {
	owner, machine, connection, source, thread string
	message                                    int64
}

func messageKey(e eventbus.Event) (journalKey, bool) {
	if e.Type != "chat.message" || (e.Source != "telegram-account" && e.Source != "telegram") || e.Owner == "" || e.Connection == "" || e.Facts["forwarded"] == "true" || !strings.HasPrefix(e.Thread, "tg:") {
		return journalKey{}, false
	}
	chat, _, _ := strings.Cut(strings.TrimPrefix(e.Thread, "tg:"), ":")
	peer, id, ok := strings.Cut(e.Ext, ":")
	if !ok || chat == "" || peer != chat || (e.Facts["msg"] != "" && e.Facts["msg"] != id) {
		return journalKey{}, false
	}
	number, err := strconv.ParseInt(id, 10, 64)
	if err != nil || number <= 0 || strconv.FormatInt(number, 10) != id {
		return journalKey{}, false
	}
	return journalKey{e.Owner, e.Machine, e.Connection, e.Source, e.Thread, number}, true
}

func parentMessageKey(e eventbus.Event) (journalKey, bool) {
	key, ok := messageKey(e)
	if !ok {
		return journalKey{}, false
	}
	raw := e.Facts["reply_to"]
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 1 || n >= key.message || strconv.FormatInt(n, 10) != raw {
		return journalKey{}, false
	}
	key.message = n
	return key, true
}

// The search of a single object can follow a direct reply which does not
// repeat its id ("I can sign in now"). It never follows an adjacent line,
// a second hop, a quote from another conversation or a different object.
// All bodies supplied here have already passed the owner's visibility and
// time bounds. Keep each parent before its replies within the response caps.
func journalMatches(events []eventbus.Event, texts map[int64]string, words, refs []string) []journalMatch {
	var direct []eventbus.Event
	for _, e := range events {
		body := texts[e.Seq]
		if body == "" {
			continue
		}
		var actual []string
		if len(refs) > 0 {
			actual = ExtractRefs(strings.ToUpper(body))
		}
		match := true
		if len(refs) > 0 {
			for _, ref := range refs {
				if !slices.Contains(actual, ref) {
					match = false
					break
				}
			}
		} else {
			low := strings.ToLower(body)
			for _, word := range words {
				if !strings.Contains(low, word) {
					match = false
					break
				}
			}
		}
		if match {
			direct = append(direct, e)
		}
	}
	replies := map[int64][]eventbus.Event{}
	if len(refs) == 1 {
		directReplyPairs(events, func(parent, child eventbus.Event) {
			actual := ExtractRefs(strings.ToUpper(texts[parent.Seq]))
			if len(actual) == 1 && actual[0] == refs[0] && unkeyedReply(texts[child.Seq]) {
				replies[parent.Seq] = append(replies[parent.Seq], child)
			}
		})
	}
	out := make([]journalMatch, 0, len(direct))
	for _, e := range direct {
		out = append(out, journalMatch{event: e})
		for _, child := range replies[e.Seq] {
			out = append(out, journalMatch{event: child, parent: "event:" + e.ID})
		}
	}
	return out
}

func unkeyedReply(body string) bool {
	low := strings.ToLower(body)
	return body != "" && !strings.Contains(low, "https://") && !strings.Contains(low, "http://") && len(ExtractRefs(strings.ToUpper(body))) == 0
}

// Follow one direct reply to a single matching message. For ordinary
// words or an object URL the reply only helps locate the conversation.
// It receives neither an evidence ID nor a place in a signed quotation.
func replyCandidates(events []eventbus.Event, texts map[int64]string, matches []journalMatch, query string, target objectLink) []journalMatch {
	if len(matches) != 1 {
		return matches
	}
	parent := matches[0].event
	text := texts[parent.Seq]
	if target.path != "" {
		if _, multi := target.excerpt(text); multi || len(ExtractRefs(strings.ToUpper(text))) > 0 {
			return matches
		}
	} else if len(catalogTerms(query)) < 2 || !unkeyedReply(text) {
		return matches
	}
	directReplyPairs(events, func(p, c eventbus.Event) {
		if p.ID == parent.ID && unkeyedReply(texts[c.Seq]) {
			matches = append(matches, journalMatch{event: c, parent: "event:" + p.ID})
		}
	})
	return matches
}

// A relation belongs to the same owner, account, machine, chat and topic.
// Neither endpoint can be ambiguous, even if a duplicate lost its content.
func directReplyPairs(events []eventbus.Event, visit func(parent, child eventbus.Event)) {
	byKey := map[journalKey]eventbus.Event{}
	for _, e := range events {
		k, ok := messageKey(e)
		if !ok {
			continue
		}
		if _, duplicate := byKey[k]; duplicate {
			byKey[k] = eventbus.Event{}
		} else {
			byKey[k] = e
		}
	}
	for _, child := range events {
		pk, ok := parentMessageKey(child)
		if !ok {
			continue
		}
		parent := byKey[pk]
		ck, _ := messageKey(child)
		if parent.ID == "" || child.ID == "" || byKey[ck].ID != child.ID || parent.Seq >= child.Seq || parent.At.After(child.At) {
			continue
		}
		visit(parent, child)
	}
}

// directContextLabels relates a line in the journal to an event being
// sorted. No ticket, guessed topic or question mark is needed. A link tells
// the worker what was answered. It cannot itself settle a case.
func directContextLabels(events []eventbus.Event, series map[string]bool) map[string]string {
	if len(series) == 0 {
		return nil
	}
	labels := map[string]string{}
	directReplyPairs(events, func(parent, child eventbus.Event) {
		if series[parent.ID] == series[child.ID] {
			return
		}
		pk, _ := messageKey(parent)
		ck, _ := messageKey(child)
		p, c := strconv.FormatInt(pk.message, 10), strconv.FormatInt(ck.message, 10)
		if series[child.ID] {
			if labels[parent.ID] == "" {
				labels[parent.ID] = " · сообщение №" + p + " · №" + c + " из серии — ответ на №" + p
			}
		} else {
			labels[child.ID] = " · №" + c + " — ответ на №" + p + " из серии"
		}
	})
	return labels
}
