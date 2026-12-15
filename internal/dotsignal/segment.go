package dotsignal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// A batch of one chat: the messages of a chat not addressed to the person gather for a while and the cheap
// model reads them together. It cuts them into segments — the messages of one topic, wherever they are in the batch —
// and says of each how likely the person needs it and where it goes: an open case, the chat's live sorting, or a new
// sorting. Never across chats: one batch is one chat.

// Option is an open case or a live sorting the model may route a segment to.
type Option struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// BatchMessage is one message of a batch as the model reads it.
type BatchMessage struct {
	ID    string `json:"id"`
	At    string `json:"at,omitempty"`
	Actor string `json:"actor,omitempty"`
	Text  string `json:"text"`
}

// Segment is one topic of a batch.
type Segment struct {
	IDs   []string `json:"ids"`
	P     float64  `json:"p"`
	Route string   `json:"route"` // case:<id>, live:<id> or new
	Why   string   `json:"why,omitempty"`
	// Set only by ParseSegments, never by the model.
	Fallback string `json:"fallback,omitempty"`
}

const (
	MissingInput       = "missing_input"
	OmittedMessage     = "missing_id"
	InvalidProbability = "bad_probability"
	OmittedReason      = "модель не назвала это сообщение"
)

// RouteNew is the route of a segment that starts a sorting of its own.
const RouteNew = "new"

// SegmentQuestion is what the model answers about a batch.
const SegmentQuestion = `Ниже — новые сообщения одного чата (у каждого id в квадратных скобках). Раздели их на темы: сегмент — сообщения одной темы, даже если они перемешаны с другими. Каждое сообщение — ровно в одном сегменте; болтовню можно собрать в один сегмент.
Для каждого сегмента оцени p — насколько вероятно, что пользователю нужно увидеть или знать эту тему сейчас. ` + FilterQuestion + `
И укажи route: "case:<id>", если тема — про одно из его открытых дел ниже; "live:<id>", если она продолжает тему идущего разбора ниже; иначе "new".`

// SegmentPrompt is the system prompt and the question about a batch.
func SegmentPrompt(about, chat string, context []string, msgs []BatchMessage, cases, live []Option) (system, prompt string) {
	if strings.TrimSpace(about) == "" {
		about = defaultAbout
	}
	var b strings.Builder
	if chat != "" {
		b.WriteString("Чат: " + chat + "\n")
	}
	if len(context) > 0 {
		b.WriteString("Чат до и вместе с новыми сообщениями:\n")
		if len(msgs) > 0 && msgs[0].Text != "" {
			b.Reset()
			if chat != "" {
				b.WriteString("Чат: " + chat + "\n")
			}
			b.WriteString("Раньше в чате (уже видел, только контекст):\n")
		}
		for _, l := range context {
			b.WriteString(l + "\n")
		}
	}
	if len(msgs) > 0 && msgs[0].Text == "" {
		// The chat as a machine read it is in the context: name the new ones by their ids there.
		ids := make([]string, len(msgs))
		for i, m := range msgs {
			ids[i] = "[" + m.ID + "]"
		}
		b.WriteString("Новые сообщения — те, что выше с id " + strings.Join(ids, ", ") + "; остальные — контекст.\n")
		msgs = nil
	} else {
		b.WriteString("Новые сообщения:\n")
	}
	for _, m := range msgs {
		b.WriteString("[" + m.ID + "] ")
		if m.At != "" {
			b.WriteString(m.At + " ")
		}
		b.WriteString(m.Actor + ": " + clipRunes(m.Text, 1500) + "\n")
	}
	if len(cases) > 0 {
		b.WriteString("Открытые дела пользователя:\n")
		for _, c := range cases {
			b.WriteString("- " + c.ID + ": " + c.Title + "\n")
		}
	}
	if len(live) > 0 {
		b.WriteString("Идёт разбор этого чата:\n")
		for _, l := range live {
			b.WriteString("- " + l.ID + ": " + l.Title + "\n")
		}
	}
	b.WriteString("\n" + SegmentQuestion + "\n")
	b.WriteString(`Ответь только JSON: {"segments": [{"ids": ["…"], "p": число 0..1, "route": "new", "why": "коротко"}]}`)
	return about, b.String()
}

var objectRe = regexp.MustCompile(`(?s)\{.*\}`)

// ParseSegments reads the segments of an answer. Every message ends in exactly one segment: an id the model left out
// gets one of its own that passes (nothing is lost because the model forgot it), an id it named twice stays in the
// first, a route to an unknown case or run becomes new.
func ParseSegments(text string, ids []string, cases, live []Option) ([]Segment, error) {
	raw := objectRe.FindString(text)
	var got struct {
		Segments []struct {
			IDs   []string `json:"ids"`
			P     *float64 `json:"p"`
			Route string   `json:"route"`
			Why   string   `json:"why"`
		} `json:"segments"`
	}
	if raw == "" || json.Unmarshal([]byte(raw), &got) != nil || len(got.Segments) == 0 {
		return nil, fmt.Errorf("no segments in the answer: %.160q", text)
	}
	known := map[string]bool{}
	for _, id := range ids {
		known[id] = true
	}
	routes := map[string]bool{RouteNew: true}
	for _, c := range cases {
		routes["case:"+c.ID] = true
	}
	for _, l := range live {
		routes["live:"+l.ID] = true
	}
	seen := map[string]bool{}
	var out []Segment
	for _, sg := range got.Segments {
		var keep []string
		for _, id := range sg.IDs {
			id = strings.Trim(strings.TrimSpace(id), "[]")
			if known[id] && !seen[id] {
				seen[id] = true
				keep = append(keep, id)
			}
		}
		if len(keep) == 0 {
			continue
		}
		// Null and absent are not a measured zero. A broken response
		// must not discard the message or attach it to a suggested case.
		seg := Segment{IDs: keep, Route: RouteNew, P: 1}
		if sg.P == nil || *sg.P < 0 || *sg.P > 1 {
			seg.Fallback = InvalidProbability
		} else {
			seg.P, seg.Why = *sg.P, clipRunes(sg.Why, 200)
			if routes[sg.Route] {
				seg.Route = sg.Route
			}
		}
		out = append(out, seg)
	}
	for _, id := range ids {
		if !seen[id] {
			out = append(out, Segment{IDs: []string{id}, P: 1, Route: RouteNew, Why: OmittedReason, Fallback: OmittedMessage})
		}
	}
	return out, nil
}

// JudgeBatch asks a model to cut a batch into segments.
func JudgeBatch(ctx context.Context, ask Asker, model string, think bool, about, chat string, context []string, msgs []BatchMessage, cases, live []Option) (Answer, error) {
	if model == "" {
		model = DefaultModel
	}
	system, prompt := SegmentPrompt(about, chat, context, msgs, cases, live)
	start := time.Now()
	out, cost, via, err := ask(ctx, model, think, system, prompt)
	a := Answer{Model: model, Think: think, Via: via, Ms: time.Since(start).Milliseconds(), CostUSD: cost.CostUSD, TokensIn: cost.In, TokensOut: cost.Out}
	if err != nil {
		return a, err
	}
	ids := make([]string, len(msgs))
	for i, m := range msgs {
		ids[i] = m.ID
	}
	a.Segments, err = ParseSegments(out, ids, cases, live)
	return a, err
}

func clipRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

// SegmentPromptVersion is a short hash of the batch cutting's prompt: a change of it asks for the regression run.
func SegmentPromptVersion() string {
	system, prompt := SegmentPrompt("{about}", "{chat}", []string{"{context}"}, []BatchMessage{{ID: "{id}", At: "{at}", Actor: "{actor}", Text: "{text}"}},
		[]Option{{ID: "{case}", Title: "{title}"}}, []Option{{ID: "{live}", Title: "{title}"}})
	sum := sha256.Sum256([]byte(SegmentQuestion + "\x00" + system + "\x00" + prompt))
	return hex.EncodeToString(sum[:])[:10]
}
