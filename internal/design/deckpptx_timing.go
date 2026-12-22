package design

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

// How a slide moves, in PowerPoint's words: a group of effects that starts when the slide opens, and one for each click.

// pptxMove is where a shape is at a moment of its effect: how far from its place (in parts of the slide), how much of
// its size, how far turned (degrees).
type pptxMove struct{ At, DX, DY, SX, SY, Turn float64 }

// pptxEffect is how a shape comes in.
type pptxEffect struct {
	DelayMs, DurMs int
	// FadeMs is how long it takes to be seen through no more; 0 is at once.
	FadeMs int
	// Shown: it was there before, and only moves.
	Shown bool
	// Wipe is the side it is uncovered from: left, right, up, down.
	Wipe  string
	Moves []pptxMove
}

// pptxRecolor is a click that gives the words of a box another colour.
type pptxRecolor struct {
	Step, DurMs int
	Color       string
}

// pptxLeave is a click that takes a shape away; it goes once what comes instead of it is there.
type pptxLeave struct{ Step, DelayMs int }

type pptxAnimItem struct {
	shapeID int
	step    int
	enter   *pptxEffect
	recolor *pptxRecolor
	leave   *pptxLeave
	words   bool // the shape is a text box
	// play: the shape is a video that starts then, after delayMs.
	play    bool
	delayMs int
}

// pptxMedia is a video of a slide, for its sound and its turns.
type pptxMedia struct {
	shapeID     int
	loop, muted bool
}

// slideTransitionXML is how the slide comes in the place of the one before it: what its board asks for, or "quick", the
// short fade a deck does when a board asks for nothing.
func slideTransitionXML(tr string) string {
	kind, ms := "", 0
	switch strings.ToLower(strings.TrimSpace(tr)) {
	case "fade":
		kind, ms = `<p:fade/>`, 380
	case "slide":
		kind, ms = `<p:push dir="l"/>`, 360
	case "zoom":
		kind, ms = `<p:zoom dir="in"/>`, 380
	case "lift":
		kind, ms = `<p:push dir="u"/>`, 380
	case "quick":
		kind, ms = `<p:fade/>`, 140
	default:
		return ""
	}
	// The exact time is a word of PowerPoint 2010; an older reader takes the plain one.
	return fmt.Sprintf(`<mc:AlternateContent xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006"><mc:Choice xmlns:p14="%s" Requires="p14">`+
		`<p:transition spd="med" p14:dur="%d">%s</p:transition></mc:Choice><mc:Fallback><p:transition spd="med">%s</p:transition></mc:Fallback></mc:AlternateContent>`,
		pptxNSp14, ms, kind, kind)
}

// pptxTimeline writes the tree of a slide's effects; every node of it has a number.
type pptxTimeline struct {
	b    strings.Builder
	id   int
	seen map[int]int // effects a text box has so far: each is told apart in the list of builds
	list strings.Builder
}

func (t *pptxTimeline) next() int { t.id++; return t.id }

func pptxFraction(v float64) string { return strconv.FormatFloat(math.Round(v*1e5)/1e5, 'f', -1, 64) }

// effect opens an effect of a shape. preset is its number in PowerPoint's own list, so that its pane names it.
func (t *pptxTimeline) effect(it pptxAnimItem, preset int, class string, subtype, delayMs int, node, body string) {
	grp := ""
	if it.words {
		n := t.seen[it.shapeID]
		t.seen[it.shapeID]++
		grp = fmt.Sprintf(` grpId="%d"`, n)
		fmt.Fprintf(&t.list, `<p:bldP spid="%d" grpId="%d"/>`, it.shapeID, n)
	}
	fmt.Fprintf(&t.b, `<p:par><p:cTn id="%d" presetID="%d" presetClass="%s" presetSubtype="%d" fill="hold"%s nodeType="%s">`+
		`<p:stCondLst><p:cond delay="%d"/></p:stCondLst><p:childTnLst>%s</p:childTnLst></p:cTn></p:par>`,
		t.next(), preset, class, subtype, grp, node, max(delayMs, 0), body)
}

func (t *pptxTimeline) show(id int, how string) string {
	return fmt.Sprintf(`<p:set><p:cBhvr><p:cTn id="%d" dur="1" fill="hold"><p:stCondLst><p:cond delay="0"/></p:stCondLst></p:cTn>`+
		`<p:tgtEl><p:spTgt spid="%d"/></p:tgtEl><p:attrNameLst><p:attrName>style.visibility</p:attrName></p:attrNameLst></p:cBhvr>`+
		`<p:to><p:strVal val="%s"/></p:to></p:set>`, t.next(), id, how)
}

func (t *pptxTimeline) filter(id, ms int, filter string) string {
	return fmt.Sprintf(`<p:animEffect transition="in" filter="%s"><p:cBhvr><p:cTn id="%d" dur="%d"/><p:tgtEl><p:spTgt spid="%d"/></p:tgtEl></p:cBhvr></p:animEffect>`,
		filter, t.next(), max(ms, 1), id)
}

// along changes one number of a shape over the time of an effect.
func (t *pptxTimeline) along(id, ms int, attr string, moves []pptxMove, value func(pptxMove) string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<p:anim calcmode="lin" valueType="num"><p:cBhvr><p:cTn id="%d" dur="%d" fill="hold"/><p:tgtEl><p:spTgt spid="%d"/></p:tgtEl>`+
		`<p:attrNameLst><p:attrName>%s</p:attrName></p:attrNameLst></p:cBhvr><p:tavLst>`, t.next(), max(ms, 1), id, attr)
	for _, m := range moves {
		fmt.Fprintf(&b, `<p:tav tm="%d"><p:val>%s</p:val></p:tav>`, int(math.Round(min(max(m.At, 0), 1)*100000)), value(m))
	}
	b.WriteString(`</p:tavLst></p:anim>`)
	return b.String()
}

func (t *pptxTimeline) enter(it pptxAnimItem, node string) {
	e := it.enter
	var body strings.Builder
	class := "entr"
	if e.Shown {
		class = "emph"
	} else {
		body.WriteString(t.show(it.shapeID, "visible"))
	}
	preset, subtype := 1, 0
	if e.FadeMs > 0 {
		preset = 10
		body.WriteString(t.filter(it.shapeID, e.FadeMs, "fade"))
	}
	if at := slices.Index([]string{"up", "right", "", "down", "", "", "", "left"}, e.Wipe); e.Wipe != "" && at >= 0 {
		preset, subtype = 22, at+1
		body.WriteString(t.filter(it.shapeID, e.DurMs, "wipe("+e.Wipe+")"))
	}
	str := func(attr, op string, of func(pptxMove) float64, plain float64) func(pptxMove) string {
		return func(m pptxMove) string {
			v := "#" + attr
			if f := of(m); math.Abs(f-plain) > 1e-5 {
				if op == "+" && f < 0 {
					v += pptxFraction(f)
				} else {
					v += op + pptxFraction(f)
				}
			}
			return `<p:strVal val="` + v + `"/>`
		}
	}
	for _, a := range []struct {
		attr, op string
		of       func(pptxMove) float64
		plain    float64
		preset   int
	}{
		{"ppt_x", "+", func(m pptxMove) float64 { return m.DX }, 0, 42},
		{"ppt_y", "+", func(m pptxMove) float64 { return m.DY }, 0, 42},
		{"ppt_w", "*", func(m pptxMove) float64 { return m.SX }, 1, 53},
		{"ppt_h", "*", func(m pptxMove) float64 { return m.SY }, 1, 53},
	} {
		if slices.ContainsFunc(e.Moves, func(m pptxMove) bool { return math.Abs(a.of(m)-a.plain) > 1e-4 }) {
			preset = a.preset
			body.WriteString(t.along(it.shapeID, e.DurMs, a.attr, e.Moves, str(a.attr, a.op, a.of, a.plain)))
		}
	}
	if slices.ContainsFunc(e.Moves, func(m pptxMove) bool { return math.Abs(m.Turn) > 0.05 }) {
		body.WriteString(t.along(it.shapeID, e.DurMs, "style.rotation", e.Moves, func(m pptxMove) string { return `<p:fltVal val="` + pptxFraction(m.Turn) + `"/>` }))
	}
	if e.Shown {
		preset, subtype = 6, 0
	}
	if body.Len() > 0 {
		t.effect(it, preset, class, subtype, e.DelayMs, node, body.String())
	}
}

func (t *pptxTimeline) item(it pptxAnimItem, node string) {
	switch {
	case it.play:
		t.effect(it, 1, "mediacall", 0, it.delayMs, node, fmt.Sprintf(`<p:cmd type="call" cmd="playFrom(0.0)"><p:cBhvr><p:cTn id="%d" dur="1" fill="hold"/>`+
			`<p:tgtEl><p:spTgt spid="%d"/></p:tgtEl></p:cBhvr></p:cmd>`, t.next(), it.shapeID))
	case it.enter != nil:
		t.enter(it, node)
	case it.recolor != nil:
		t.effect(it, 3, "emph", 2, 0, node, fmt.Sprintf(`<p:animClr clrSpc="rgb" dir="cw"><p:cBhvr override="childStyle"><p:cTn id="%d" dur="%d" fill="hold"/>`+
			`<p:tgtEl><p:spTgt spid="%d"/></p:tgtEl><p:attrNameLst><p:attrName>style.color</p:attrName></p:attrNameLst></p:cBhvr>`+
			`<p:to><a:srgbClr val="%s"/></p:to></p:animClr>`, t.next(), max(it.recolor.DurMs, 1), it.shapeID, strings.ToUpper(it.recolor.Color)))
	case it.leave != nil:
		t.effect(it, 1, "exit", 0, it.leave.DelayMs, node, t.show(it.shapeID, "hidden"))
	}
}

func (it pptxAnimItem) starts() int {
	switch {
	case it.enter != nil:
		return it.enter.DelayMs
	case it.leave != nil:
		return it.leave.DelayMs
	}
	return it.delayMs
}

// slideTimingXML is the timing of a slide: its effects by clicks (0 is the opening of the slide), and its videos.
func slideTimingXML(items []pptxAnimItem, videos []pptxMedia) string {
	if len(items) == 0 && len(videos) == 0 {
		return ""
	}
	t := &pptxTimeline{id: 2, seen: map[int]int{}} // 1 is the root, 2 the sequence of clicks.
	clicks := map[int][]pptxAnimItem{}
	for _, it := range items {
		clicks[it.step] = append(clicks[it.step], it)
	}
	steps := make([]int, 0, len(clicks))
	for s := range clicks {
		steps = append(steps, s)
	}
	slices.Sort(steps)
	for _, s := range steps {
		group := clicks[s]
		slices.SortStableFunc(group, func(a, b pptxAnimItem) int { return a.starts() - b.starts() })
		// The first group goes by itself when the slide opens: it waits for the sequence, not for a click.
		begins, node := `<p:cond delay="indefinite"/>`, "clickEffect"
		if s == 0 {
			begins, node = begins+`<p:cond evt="onBegin" delay="0"><p:tn val="2"/></p:cond>`, "withEffect"
		}
		fmt.Fprintf(&t.b, `<p:par><p:cTn id="%d" fill="hold"><p:stCondLst>%s</p:stCondLst><p:childTnLst>`+
			`<p:par><p:cTn id="%d" fill="hold"><p:stCondLst><p:cond delay="0"/></p:stCondLst><p:childTnLst>`, t.next(), begins, t.next())
		for _, it := range group {
			t.item(it, node)
			node = "withEffect"
		}
		t.b.WriteString(`</p:childTnLst></p:cTn></p:par></p:childTnLst></p:cTn></p:par>`)
	}

	var b strings.Builder
	b.WriteString(`<p:timing><p:tnLst><p:par><p:cTn id="1" dur="indefinite" restart="never" nodeType="tmRoot"><p:childTnLst>`)
	if t.b.Len() > 0 {
		b.WriteString(`<p:seq concurrent="1" nextAc="seek"><p:cTn id="2" dur="indefinite" nodeType="mainSeq"><p:childTnLst>` + t.b.String() +
			`</p:childTnLst></p:cTn><p:prevCondLst><p:cond evt="onPrev" delay="0"><p:tgtEl><p:sldTgt/></p:tgtEl></p:cond></p:prevCondLst>` +
			`<p:nextCondLst><p:cond evt="onNext" delay="0"><p:tgtEl><p:sldTgt/></p:tgtEl></p:cond></p:nextCondLst></p:seq>`)
	}
	for _, v := range videos {
		sound, turns := `vol="80000"`, ""
		if v.muted {
			sound += ` mute="1"`
		}
		if v.loop {
			turns = ` repeatCount="indefinite"`
		}
		fmt.Fprintf(&b, `<p:video><p:cMediaNode %s><p:cTn id="%d"%s fill="hold" display="0"><p:stCondLst><p:cond delay="indefinite"/></p:stCondLst></p:cTn>`+
			`<p:tgtEl><p:spTgt spid="%d"/></p:tgtEl></p:cMediaNode></p:video>`, sound, t.next(), turns, v.shapeID)
	}
	b.WriteString(`</p:childTnLst></p:cTn></p:par></p:tnLst>`)
	if t.list.Len() > 0 {
		b.WriteString(`<p:bldLst>` + t.list.String() + `</p:bldLst>`)
	}
	b.WriteString(`</p:timing>`)
	return b.String()
}
