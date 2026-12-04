package dot

import (
	"encoding/json"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/widgetcatalog"
)

// The cards of the feed's own kinds — process, meeting, agenda, files and media — are trees of the widget primitives
// too: legacyTree builds the tree from the flat fields a worker reported, so the feed draws every card
// with one renderer on the design's tokens. The flat fields stay for the heading and the thread.

type tnode = map[string]any

func tn(t string, props tnode, kids ...tnode) tnode {
	n := tnode{"type": t}
	if len(props) > 0 {
		n["props"] = props
	}
	var list []any
	for _, k := range kids {
		if k != nil {
			list = append(list, k)
		}
	}
	if len(list) > 0 {
		n["children"] = list
	}
	return n
}

func isoMs(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

func cut(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

func initials(name string) string {
	var out []rune
	for _, w := range strings.Fields(name) {
		r, _ := utf8.DecodeRuneInString(w)
		out = append(out, r)
		if len(out) == 2 {
			break
		}
	}
	return strings.ToUpper(string(out))
}

var fileKinds = map[string]string{"pdf": "pdf", "xls": "xls", "xlsx": "xls", "csv": "xls", "doc": "doc", "docx": "doc",
	"txt": "doc", "md": "doc", "png": "img", "jpg": "img", "jpeg": "img", "gif": "img", "webp": "img", "svg": "img",
	"zip": "zip", "tar": "zip", "gz": "zip", "go": "code", "ts": "code", "js": "code", "py": "code", "json": "code"}

var artifactIcons = map[string]string{"doc": "file-text", "board": "square-kanban", "draft": "square-pen"}

func legacyTree(r *Result) json.RawMessage {
	var card tnode
	switch r.Kind {
	case "process":
		p := r.Process
		if p == nil || len(p.Stages) < 2 {
			return nil
		}
		items := make([]any, 0, len(p.Stages))
		for _, s := range p.Stages[:min(8, len(p.Stages))] {
			it := tnode{"label": cut(s.Label, 40), "progress": max(0, min(100, s.Progress))}
			if s.Weight > 0 {
				it["weight"] = max(0.1, min(10, s.Weight))
			}
			items = append(items, it)
		}
		st := tnode{"items": items}
		if p.Now != "" {
			st["now"] = cut(p.Now, 160)
		}
		if at := isoMs(p.ETAAt); at != "" {
			st["eta"] = at
		}
		if len(p.Meta) > 0 {
			icons := map[string]string{"machine": "cpu", "cost": "chart-column", "time": "clock", "commits": "git-commit-horizontal"}
			var meta []any
			for _, m := range p.Meta[:min(4, len(p.Meta))] {
				meta = append(meta, tnode{"icon": icons[m.Kind], "text": cut(m.Text, 60)})
			}
			st["meta"] = meta
		}
		var preview tnode
		if pv := p.Preview; pv != nil {
			switch pv.Kind {
			case "frame":
				preview = tn("preview", tnode{"kind": "frame", "image": pv.URL, "label": cut(pv.Label, 80)})
			case "log":
				lines := make([]any, 0, len(pv.Lines))
				for _, l := range pv.Lines[max(0, len(pv.Lines)-8):] {
					lines = append(lines, cut(l, 200))
				}
				preview = tn("preview", tnode{"kind": "log", "lines": lines})
			case "none":
				preview = tn("preview", tnode{"kind": "none", "label": cut(pv.Label, 80)})
			}
		}
		stop := tn("keys", tnode{"items": []any{tnode{"label": "Остановить", "icon": "circle-stop", "action": "reply",
			"text": cut("Остановить процесс: "+r.Title, 400)}}})
		card = tn("card", tnode{"title": cut(r.Title, 120)}, preview, tn("stages", st), stop)
	case "meeting":
		m := r.Meeting
		if m == nil || m.StartsAt <= 0 {
			return nil
		}
		end := m.EndsAt
		if end <= m.StartsAt {
			end = m.StartsAt + 30*60_000
		}
		mt := tnode{"title": cut(firstNonEmpty(r.Title, m.Subject, "Встреча"), 160), "start": isoMs(m.StartsAt), "end": isoMs(end)}
		if m.Location != "" {
			mt["place"] = cut(m.Location, 120)
			mt["placeIcon"] = "camera"
		}
		if u := firstNonEmpty(m.JoinURL, m.LocationURL); u != "" {
			mt["url"] = u
		}
		if len(m.Participants) > 0 {
			var people []any
			for _, p := range m.Participants[:min(12, len(m.Participants))] {
				st := "unknown"
				if p.Confirmed {
					st = "yes"
				}
				people = append(people, tnode{"name": cut(p.Name, 80), "initials": initials(p.Name), "status": st})
			}
			mt["people"] = people
		}
		var prep, made tnode
		if len(m.Prep) > 0 {
			var steps []any
			for _, p := range m.Prep[:min(10, len(m.Prep))] {
				steps = append(steps, tnode{"text": cut(p, 200)})
			}
			prep = tn("steps", tnode{"items": steps})
		}
		if len(m.Artifacts) > 0 {
			var rows []any
			for _, a := range m.Artifacts[:min(30, len(m.Artifacts))] {
				icon := artifactIcons[a.Kind]
				if icon == "" {
					icon = "files"
				}
				row := tnode{"icon": icon, "title": cut(a.Title, 160), "url": a.URL}
				if a.Details != "" {
					row["sub"] = cut(a.Details, 240)
				}
				rows = append(rows, row)
			}
			made = tn("list", tnode{"items": rows, "collapse": 3})
		}
		var keys []any
		if j := firstNonEmpty(m.JoinURL, m.LocationURL); j != "" {
			keys = append(keys, tnode{"label": "Подключиться", "icon": "camera", "action": "open", "url": j, "primary": true, "until": isoMs(end)})
		}
		keys = append(keys, tnode{"label": "Опоздаю на 10 минут", "action": "reply", "text": "Опоздаю на 10 минут", "until": isoMs(end)})
		card = tn("card", nil, tn("meeting", mt), prep, made, tn("keys", tnode{"items": keys}))
	case "agenda":
		if len(r.Agenda) == 0 {
			return nil
		}
		var items []any
		for _, a := range r.Agenda[:min(12, len(r.Agenda))] {
			it := tnode{"title": cut(a.Title, 160)}
			if s := isoMs(a.StartsAt); s != "" {
				it["start"] = s
			}
			if e := isoMs(a.EndsAt); e != "" && a.EndsAt > a.StartsAt {
				it["end"] = e
			}
			if a.Subtitle != "" {
				it["note"] = cut(a.Subtitle, 120)
			}
			switch a.Tone {
			case "deadline":
				it["tone"] = "danger"
			case "meeting":
				it["tone"] = "info"
			}
			items = append(items, it)
		}
		card = tn("card", tnode{"title": cut(firstNonEmpty(r.Title, "План дня"), 120)}, tn("agenda", tnode{"items": items}))
	case "files":
		if len(r.Files) == 0 {
			return nil
		}
		var items []any
		for _, f := range r.Files[:min(12, len(r.Files))] {
			ext := strings.ToLower(strings.TrimPrefix(firstNonEmpty(f.Type, path.Ext(f.Name)), "."))
			kind := fileKinds[ext]
			if kind == "" {
				kind = "other"
			}
			it := tnode{"name": cut(f.Name, 160), "kind": kind, "url": f.URL}
			if meta := strings.Join(nonEmpty(f.Size, f.Details), " · "); meta != "" {
				it["meta"] = cut(meta, 60)
			}
			items = append(items, it)
		}
		card = tn("card", tnode{"title": cut(r.Title, 120)}, tn("files", tnode{"items": items}))
	case "media":
		if len(r.Media) == 0 {
			return nil
		}
		var items []any
		for _, m := range r.Media[:min(6, len(r.Media))] {
			img := firstNonEmpty(m.PreviewURL, m.URL)
			if m.Kind == "video" && m.PreviewURL == "" {
				img = ""
			}
			it := tnode{"url": m.URL, "video": m.Kind == "video"}
			if img != "" {
				it["image"] = img
			}
			if m.Title != "" {
				it["label"] = cut(m.Title, 80)
			}
			items = append(items, it)
		}
		card = tn("card", tnode{"title": cut(r.Title, 120)}, tn("media", tnode{"items": items}))
	default:
		return nil
	}
	if props, ok := card["props"].(tnode); ok && props["title"] == "" {
		delete(props, "title")
		if len(props) == 0 {
			delete(card, "props")
		}
	}
	raw, err := json.Marshal(card)
	if err != nil {
		return nil
	}
	// A legacy card that does not make a valid tree (a field past a limit) keeps its own renderer.
	if _, findings := widgetcatalog.CheckTreeRaw(raw); len(findings) > 0 {
		return nil
	}
	return raw
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func nonEmpty(values ...string) []string {
	var out []string
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			out = append(out, strings.TrimSpace(v))
		}
	}
	return out
}
