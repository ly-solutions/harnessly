package widgetcatalog

import (
	"fmt"
	"strings"
	"time"
)

// Presets: every block of the catalog is a ready tree of primitives. Expand turns the blocks of a tree into their
// trees, so a renderer knows only the primitives, and an agent that wants a variation takes the expanded tree of a
// block (widget_catalog) and rearranges it.

type nodeMap = map[string]any

func nd(t string, props nodeMap, kids ...nodeMap) nodeMap {
	n := nodeMap{"type": t}
	if len(props) > 0 {
		n["props"] = props
	}
	if len(kids) > 0 {
		list := make([]any, 0, len(kids))
		for _, k := range kids {
			if k != nil {
				list = append(list, k)
			}
		}
		n["children"] = list
	}
	return n
}

// pick copies the non-empty values of src into a new map, under the same key or a renamed one ("src:dst").
func pick(src nodeMap, pairs ...string) nodeMap {
	out := nodeMap{}
	for _, p := range pairs {
		from, to := p, p
		for i := 0; i < len(p); i++ {
			if p[i] == ':' {
				from, to = p[:i], p[i+1:]
			}
		}
		if v, ok := src[from]; ok && v != nil && v != "" {
			out[to] = v
		}
	}
	return out
}

func str(m nodeMap, k string) string { s, _ := m[k].(string); return s }

func textNode(s string, tone string) nodeMap {
	if s == "" {
		return nil
	}
	p := nodeMap{"text": s}
	if tone != "" {
		p["tone"] = tone
	}
	return nd("text", p)
}

func linkKey(url, label string) nodeMap {
	if url == "" {
		return nil
	}
	return nd("keys", nodeMap{"items": []any{nodeMap{"label": label, "icon": "external-link", "action": "open", "url": url}}})
}

func msToISO(v any) string {
	f, _ := v.(float64)
	if f == 0 {
		return ""
	}
	return time.UnixMilli(int64(f)).UTC().Format(time.RFC3339)
}

func metricChart(p nodeMap) nodeMap {
	m, _ := p["metric"].(map[string]any)
	if m == nil {
		return nil
	}
	series, _ := m["series"].([]any)
	if len(series) < 2 {
		// One point is no line: show it as a number.
		if len(series) == 0 {
			return nil
		}
		pt, _ := series[0].(map[string]any)
		v := fmt.Sprint(pt["value"])
		if u := str(m, "unit"); u != "" {
			v += " " + u
		}
		item := nodeMap{"value": v, "label": "сейчас"}
		if d := str(m, "delta"); d != "" {
			item["delta"] = d
		}
		return nd("stats", nodeMap{"items": []any{item}})
	}
	points := make([]any, 0, len(series))
	times := make([]any, 0, len(series))
	for _, s := range series {
		pt, _ := s.(map[string]any)
		points = append(points, pt["value"])
		times = append(times, msToISO(pt["at"]))
	}
	c := nodeMap{"points": points, "times": times}
	for k, v := range pick(m, "unit", "delta", "impact:foot") {
		c[k] = v
	}
	if t := str(p, "tone"); t != "" {
		c["tone"] = t
	}
	if v := str(p, "value"); v != "" {
		c["value"] = v
	}
	if n, ok := m["normal"].(map[string]any); ok {
		c["band"] = []any{n["min"], n["max"]}
		if l := str(n, "label"); l != "" {
			c["bandLabel"] = l
		}
	}
	if th, ok := m["threshold"].(map[string]any); ok {
		c["threshold"] = th["value"]
		if l := str(th, "label"); l != "" {
			c["thresholdLabel"] = l
		}
	}
	if d, ok := m["deployment"].(map[string]any); ok {
		at, _ := d["at"].(float64)
		best := -1
		for i, s := range series {
			pt, _ := s.(map[string]any)
			if f, _ := pt["at"].(float64); f <= at {
				best = i
			}
		}
		if best >= 0 {
			mark := nodeMap{"index": float64(best)}
			if l := str(d, "label"); l != "" {
				mark["label"] = l
			}
			c["mark"] = mark
		}
	}
	return nd("chart", c)
}

var presets = map[string]func(p nodeMap) nodeMap{
	"ticket": func(p nodeMap) nodeMap {
		card := pick(p, "title", "tone", "url")
		card["icon"] = "plane"
		var stats nodeMap
		if v := str(p, "value"); v != "" {
			stats = nd("stats", nodeMap{"items": []any{nodeMap{"value": v, "label": "цена"}}})
		}
		return nd("card", card,
			nd("route", pick(p, "from", "to", "departure:depart", "arrival:arrive", "duration")),
			stats, linkKey(str(p, "url"), "Открыть"))
	},
	"deal": func(p nodeMap) nodeMap {
		card := pick(p, "title", "subtitle", "tone")
		card["icon"] = "chart-column"
		var kids []nodeMap
		if v := str(p, "value"); v != "" {
			kids = append(kids, nd("stats", nodeMap{"items": []any{nodeMap{"value": v, "label": "сумма"}}}))
		}
		if st, ok := p["stages"].([]any); ok && len(st) >= 2 {
			cur, _ := p["stage"].(float64)
			items := make([]any, 0, len(st))
			for i, s := range st {
				prog := 0.0
				if float64(i) < cur {
					prog = 100
				} else if float64(i) == cur {
					prog = 50
				}
				items = append(items, nodeMap{"label": s, "progress": prog})
			}
			kids = append(kids, nd("stages", nodeMap{"items": items}))
		}
		return nd("card", card, kids...)
	},
	"issue": func(p nodeMap) nodeMap { return entity(p, "square-kanban") },
	"mr":    func(p nodeMap) nodeMap { return entity(p, "git-merge") },
	"doc-digest": func(p nodeMap) nodeMap {
		card := pick(p, "title", "url")
		card["icon"] = "file-text"
		sub := str(p, "period")
		if n, _ := p["readingMinutes"].(float64); n > 0 {
			if sub != "" {
				sub += " · "
			}
			sub += fmt.Sprintf("%d мин чтения", int(n))
		}
		if sub != "" {
			card["subtitle"] = sub
		}
		var steps nodeMap
		if pts, ok := p["points"].([]any); ok && len(pts) > 0 {
			items := make([]any, 0, len(pts))
			for _, x := range pts {
				m, _ := x.(map[string]any)
				items = append(items, nodeMap{"text": str(m, "title"), "sub": str(m, "meaning")})
			}
			steps = nd("steps", nodeMap{"items": items})
		}
		return nd("card", card, steps, linkKey(str(p, "url"), "Открыть документ"))
	},
	"draft-message": func(p nodeMap) nodeMap {
		return nd("card", nodeMap{"title": "Черновик", "icon": "message-square"},
			nd("draft", nodeMap{"text": p["text"], "recipient": p["recipient"], "copy": true, "editable": true}))
	},
	"file": func(p nodeMap) nodeMap {
		return nd("card", pick(p, "tone"),
			nd("files", nodeMap{"items": []any{nodeMap{"name": p["title"], "kind": "other", "url": p["url"]}}}),
			textNode(str(p, "text"), "muted"))
	},
	"image": func(p nodeMap) nodeMap {
		item := nodeMap{"image": p["url"]}
		if t := str(p, "title"); t != "" {
			item["label"] = t
		}
		return nd("card", pick(p, "tone"), nd("media", nodeMap{"items": []any{item}}), textNode(str(p, "text"), "muted"))
	},
	"choice": func(p nodeMap) nodeMap {
		ch, _ := p["choices"].([]any)
		opts := make([]any, 0, len(ch))
		for _, c := range ch {
			opts = append(opts, nodeMap{"label": c})
		}
		return nd("card", pick(p, "title"),
			nd("options", nodeMap{"id": "choice", "mode": "single", "options": opts}),
			nd("keys", nodeMap{"items": []any{nodeMap{"label": "Выбрать", "action": "choose", "choice": "choice", "primary": true}}}))
	},
	"metric": func(p nodeMap) nodeMap {
		card := pick(p, "title", "tone")
		card["icon"] = "chart-line"
		return nd("card", card, metricChart(p))
	},
	"alert": func(p nodeMap) nodeMap {
		card := pick(p, "title", "url")
		card["icon"] = "triangle-alert"
		card["tone"] = "danger"
		if t := str(p, "tone"); t != "" {
			card["tone"] = t
		}
		return nd("card", card, textNode(str(p, "text"), ""), metricChart(p), linkKey(str(p, "url"), "Открыть"))
	},
	"watch": func(p nodeMap) nodeMap {
		rows := func(k, icon string) nodeMap {
			list, _ := p[k].([]any)
			if len(list) == 0 {
				return nil
			}
			items := make([]any, 0, len(list))
			for _, x := range list {
				m, _ := x.(map[string]any)
				items = append(items, nodeMap{"icon": icon, "title": str(m, "name"), "sub": str(m, "what")})
			}
			return nd("list", nodeMap{"items": items})
		}
		var asks []nodeMap
		if list, ok := p["ask"].([]any); ok {
			for i, x := range list {
				m, _ := x.(map[string]any)
				opts, _ := m["options"].([]any)
				o := make([]any, 0, len(opts))
				for _, v := range opts {
					o = append(o, nodeMap{"label": v})
				}
				if len(o) >= 2 {
					asks = append(asks, textNode(str(m, "question"), ""), nd("options", nodeMap{"id": fmt.Sprintf("ask%d", i), "mode": "single", "options": o}))
				}
			}
		}
		kids := []nodeMap{rows("added", "eye"), rows("offer", "plus")}
		kids = append(kids, asks...)
		return nd("card", nodeMap{"title": p["title"], "icon": "eye"}, kids...)
	},
	"compare": func(p nodeMap) nodeMap {
		opts, _ := p["options"].([]any)
		rows, _ := p["rows"].([]any)
		cols := []any{nodeMap{}}
		table := nodeMap{}
		var keys []any
		for i, o := range opts {
			m, _ := o.(map[string]any)
			cols = append(cols, nodeMap{"label": m["name"]})
			rec, _ := m["recommended"].(bool)
			if rec {
				table["highlight"] = i + 1
			}
			keys = append(keys, nodeMap{"label": "Беру " + str(m, "name"), "action": "reply", "text": "Выбираю " + str(m, "name"), "primary": rec})
		}
		cells := make([]any, 0, len(rows))
		for r, label := range rows {
			row := []any{label}
			for _, o := range opts {
				m, _ := o.(map[string]any)
				c, _ := m["cells"].([]any)
				v := any("—")
				if r < len(c) {
					v = c[r]
				}
				row = append(row, v)
			}
			cells = append(cells, row)
		}
		table["columns"], table["rows"] = cols, cells
		card := pick(p, "title")
		card["icon"] = "arrow-left-right"
		var choose nodeMap
		if b, _ := p["choose"].(bool); b {
			choose = nd("keys", nodeMap{"items": keys})
		}
		return nd("card", card, nd("table", table), textNode(str(p, "why"), "muted"), choose)
	},
	"rollout": func(p nodeMap) nodeMap {
		card := pick(p, "title", "tone")
		card["icon"] = "rocket"
		if card["title"] == nil {
			card["title"] = "Выкат"
		}
		var sub []string
		for _, k := range []string{"version", "env"} {
			if s := str(p, k); s != "" {
				sub = append(sub, s)
			}
		}
		if len(sub) > 0 {
			card["subtitle"] = strings.Join(sub, " · ")
		}
		var log nodeMap
		if l, ok := p["log"].([]any); ok && len(l) > 0 {
			log = nd("preview", nodeMap{"kind": "log", "lines": l})
		}
		var keys []any
		if u := str(p, "url"); u != "" {
			keys = append(keys, nodeMap{"label": "Пайплайн", "icon": "external-link", "action": "open", "url": u})
		}
		if b, _ := p["stop"].(bool); b {
			keys = append(keys, nodeMap{"label": "Остановить выкат", "action": "reply", "text": "Остановить выкат"})
		}
		var k nodeMap
		if len(keys) > 0 {
			k = nd("keys", nodeMap{"items": keys})
		}
		return nd("card", card, nd("stages", pick(p, "stages:items", "now", "eta")), log, k)
	},
	"kpi-row": func(p nodeMap) nodeMap {
		card := pick(p, "title", "url")
		card["icon"] = "chart-column"
		if s := str(p, "period"); s != "" {
			card["subtitle"] = s
		}
		return nd("card", card, nd("stats", pick(p, "items")))
	},
	"gallery": func(p nodeMap) nodeMap {
		card := pick(p, "title")
		card["icon"] = "images"
		return nd("card", card, nd("media", pick(p, "items")), textNode(str(p, "text"), "muted"))
	},
	"progress-list": func(p nodeMap) nodeMap {
		items, _ := p["items"].([]any)
		done, failed := 0, 0
		for _, it := range items {
			m, _ := it.(map[string]any)
			switch m["state"] {
			case "done":
				done++
			case "failed":
				failed++
			}
		}
		card := pick(p, "title")
		card["icon"] = "list-checks"
		sub := fmt.Sprintf("готово %d из %d", done, len(items))
		if failed > 0 {
			sub += fmt.Sprintf(", ошибок %d", failed)
			card["tone"] = "danger"
		}
		card["subtitle"] = sub
		var stop nodeMap
		if b, _ := p["stop"].(bool); b && done+failed < len(items) {
			stop = nd("keys", nodeMap{"items": []any{nodeMap{"label": "Остановить", "action": "reply", "text": "Остановить: " + str(p, "title")}}})
		}
		return nd("card", card, nd("progress", pick(p, "items", "collapse")), stop)
	},
}

func entity(p nodeMap, icon string) nodeMap {
	card := pick(p, "title", "subtitle", "tone", "url")
	card["icon"] = icon
	var status nodeMap
	if s := str(p, "status"); s != "" {
		status = nd("kv", nodeMap{"items": []any{nodeMap{"label": "Статус", "value": s}}})
	}
	return nd("card", card, status, linkKey(str(p, "url"), "Открыть"))
}

// Expand returns the tree with every block of the catalog replaced by its preset; primitives are copied as they
// are. Call it on a checked tree.
func Expand(obj map[string]any) map[string]any {
	t, _ := obj["type"].(string)
	if _, ok := Lookup(t); ok {
		props, _ := obj["props"].(map[string]any)
		if f, ok := presets[t]; ok {
			return Expand(f(props))
		}
		return nd("card", nodeMap{"title": t})
	}
	out := make(map[string]any, len(obj))
	for k, v := range obj {
		out[k] = v
	}
	if kids, ok := obj["children"].([]any); ok {
		list := make([]any, 0, len(kids))
		for _, k := range kids {
			if m, ok := k.(map[string]any); ok {
				list = append(list, Expand(m))
			}
		}
		out["children"] = list
	}
	return out
}
