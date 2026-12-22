package design

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The PPTX writer: an Office Open XML presentation that PowerPoint, Keynote and LibreOffice open with full fidelity.
// Each slide carries a full-bleed background picture (its editable text and animated media taken out), animated GIFs
// and embedded MP4 videos (with native autoplay/loop/mute), editable text boxes with hyperlinks, slide transitions
// (<p:transition>), step & entrance animations (<p:timing>), speaker notes, deck theme palette, and embedded fonts.

// pptxRun is a piece of a paragraph in one style, or a line break. Sizes are the board's pixels.
type pptxRun struct {
	Text      string
	Br        bool
	Size      float64
	Bold      bool
	Weight    int // the board's own weight, 0 when it is not known
	Italic    bool
	Underline bool
	Strike    bool
	// Color is RRGGBB; Alpha is 0..1 (1 opaque).
	Color   string
	Alpha   float64
	Font    string
	Spacing float64
	// Href is an optional hyperlink: an address (http://, https://, mailto:) or a slide of the deck ("#3").
	Href string
	// Shadow is the glow or shadow of the words; nil for none.
	Shadow *pptxShadow
}

// pptxShadow is a shadow in the board's pixels: how far it is moved and how soft it is.
type pptxShadow struct {
	Color      string
	Alpha      float64
	X, Y, Blur float64
}

// pptxLink is a place on a slide that opens an address or a slide when pressed.
type pptxLink struct {
	X, Y, W, H float64
	Href       string
}

// pptxText is a text box: its place in the board's pixels, the text's alignment ("l", "ctr", "r", "just") and line
// height, optional reveal step/motion/delay, and the paragraph's runs. Wrap is true for a text of several lines.
type pptxText struct {
	X, Y, W, H float64
	Align      string
	LineH      float64
	// Indent is how much further the first line starts.
	Indent  float64
	Wrap    bool
	Step    int
	Motion  string
	DelayMs int
	Runs    []pptxRun
}

// pptxCut is how a picture or a video is shown in its box: the part cut on each side (left, top, right, bottom; 0..1)
// and the radius of its corners.
type pptxCut struct {
	Crop   [4]float64
	Radius float64
}

// fill is the picture's stretch, geometry the shape of its box of w by h.
func (c pptxCut) fill() string {
	if c.Crop == [4]float64{} {
		return `<a:stretch><a:fillRect/></a:stretch>`
	}
	at := func(i int) int { return int(math.Round(min(max(c.Crop[i], 0), 0.99) * 100000)) }
	return fmt.Sprintf(`<a:srcRect l="%d" t="%d" r="%d" b="%d"/><a:stretch><a:fillRect/></a:stretch>`, at(0), at(1), at(2), at(3))
}

func (c pptxCut) geometry(w, h float64) string {
	if c.Radius < 1 || w <= 0 || h <= 0 {
		return `<a:prstGeom prst="rect"><a:avLst/></a:prstGeom>`
	}
	return fmt.Sprintf(`<a:prstGeom prst="roundRect"><a:avLst><a:gd name="adj" fmla="val %d"/></a:avLst></a:prstGeom>`,
		int(math.Round(min(c.Radius/min(w, h), 0.5)*100000)))
}

// pptxImage is an overlay picture placed on a slide (e.g. an animated GIF so it stays live instead of flattening).
type pptxImage struct {
	X, Y, W, H float64
	pptxCut
	// Over: it lies over the slide's videos, not under them.
	Over    bool
	Ext     string // lowercase without dot: "gif", "png", "jpg"
	Data    []byte
	Name    string
	Step    int
	Motion  string
	DelayMs int
}

// pptxVideo is a playable media clip embedded on a slide, with a poster image as preview.
type pptxVideo struct {
	X, Y, W, H float64
	pptxCut
	Ext       string // lowercase without dot: "mp4", "m4v", "mov"
	Media     []byte
	Poster    []byte
	PosterExt string // "png" or "jpg"
	Name      string
	Autoplay  bool
	Loop      bool
	Muted     bool
	DelayMs   int
	Step      int
}

// pptxThemeSpec defines the presentation's theme colours (6-char uppercase hex) and default typeface.
type pptxThemeSpec struct {
	Name    string
	Major   string
	Minor   string
	DK1     string
	LT1     string
	DK2     string
	LT2     string
	Accent1 string
	Accent2 string
	Accent3 string
	Accent4 string
	Accent5 string
	Accent6 string
}

type pptxSlide struct {
	Title   string
	Picture []byte
	// At is the place of the picture on the slide (x, y, w, h); zero for the whole of it. Back is the colour beside it.
	At         [4]float64
	Back       string
	Links      []pptxLink
	Images     []pptxImage
	Texts      []pptxText
	Videos     []pptxVideo
	Transition string
	Notes      string
}

type pptxDeck struct {
	Title  string
	W, H   int
	Slides []pptxSlide
	Lang   string
	Theme  *pptxThemeSpec
	Fonts  []pptxEmbeddedFont
}

const (
	pptxWidthEMU = 12192000
	// pptxSideMaxEMU is 56 inches, the longest side a slide may have.
	pptxSideMaxEMU = 51206400
	pptxNSa        = "http://schemas.openxmlformats.org/drawingml/2006/main"
	pptxNSr        = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	pptxNSp        = "http://schemas.openxmlformats.org/presentationml/2006/main"
	pptxNSp14      = "http://schemas.microsoft.com/office/powerpoint/2010/main"
	pptxRelBase    = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"
	pptxRelMedia   = "http://schemas.microsoft.com/office/2007/relationships/media"
	pptxXMLHeader  = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	pptxMaxBoxes   = 300
)

// pptxType is the content type of a part kind.
const (
	ctMain  = "application/vnd.openxmlformats-officedocument.presentationml."
	ctRels  = "application/vnd.openxmlformats-package.relationships+xml"
	ctTheme = "application/vnd.openxmlformats-officedocument.theme+xml"
	ctCore  = "application/vnd.openxmlformats-package.core-properties+xml"
	ctApp   = "application/vnd.openxmlformats-officedocument.extended-properties+xml"
)

// pptxRel is one relationship entry in a .rels file.
type pptxRel struct {
	ID       string
	Type     string
	Target   string
	External bool
}

// pptxEsc is a string for XML text or an attribute: the characters XML cannot hold are dropped.
func pptxEsc(s string) string {
	var clean strings.Builder
	for _, r := range s {
		if r == '\t' || r == '\n' || r == '\r' || (r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || r >= 0x10000 {
			clean.WriteRune(r)
		}
	}
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(clean.String()))
	return strings.ReplaceAll(b.String(), "&#34;", "&quot;")
}

func relsXML(rels [][3]string) string {
	out := make([]pptxRel, len(rels))
	for i, r := range rels {
		out[i] = pptxRel{ID: r[0], Type: r[1], Target: r[2]}
	}
	return relsListXML(out)
}

func relsListXML(rels []pptxRel) string {
	var b strings.Builder
	b.WriteString(pptxXMLHeader + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for _, r := range rels {
		if r.External {
			fmt.Fprintf(&b, `<Relationship Id="%s" Type="%s" Target="%s" TargetMode="External"/>`, r.ID, r.Type, pptxEsc(r.Target))
		} else {
			fmt.Fprintf(&b, `<Relationship Id="%s" Type="%s" Target="%s"/>`, r.ID, r.Type, pptxEsc(r.Target))
		}
	}
	b.WriteString(`</Relationships>`)
	return b.String()
}

func emu(px, scale float64) int { return int(math.Round(px * scale)) }

// size is the slide's size. PowerPoint opens no slide with a side over 56 inches: a long page is made smaller whole.
func (d pptxDeck) size() (cx, cy int) {
	w := float64(pptxWidthEMU)
	h := w * float64(d.H) / float64(d.W)
	if h > pptxSideMaxEMU {
		w, h = w*pptxSideMaxEMU/h, pptxSideMaxEMU
	}
	return int(math.Round(w)), int(math.Round(h))
}

func pptxSizeAttr(px, scale float64) string {
	sz := int(math.Round(px * scale / 12700 * 100))
	if sz < 100 {
		sz = 100
	}
	if sz > 400000 {
		sz = 400000
	}
	return strconv.Itoa(sz)
}

func safePPTXHref(href string) bool {
	h := strings.ToLower(strings.TrimSpace(href))
	return strings.HasPrefix(h, "https://") || strings.HasPrefix(h, "http://") || strings.HasPrefix(h, "mailto:")
}

func (r pptxRun) props(tag string, scale float64, lang string, linkRID string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<a:%s lang="%s" sz="%s"`, tag, pptxEsc(lang), pptxSizeAttr(r.Size, scale))
	if r.Bold {
		b.WriteString(` b="1"`)
	} else {
		b.WriteString(` b="0"`)
	}
	if r.Italic {
		b.WriteString(` i="1"`)
	} else {
		b.WriteString(` i="0"`)
	}
	if r.Underline {
		b.WriteString(` u="sng"`)
	}
	if r.Strike {
		b.WriteString(` strike="sngStrike"`)
	}
	if r.Spacing != 0 {
		fmt.Fprintf(&b, ` spc="%d"`, int(math.Round(r.Spacing*scale/12700*100)))
	}
	b.WriteString(` dirty="0">`)
	b.WriteString(`<a:solidFill><a:srgbClr val="` + strings.ToUpper(r.Color) + `">`)
	if r.Alpha > 0 && r.Alpha < 0.995 {
		fmt.Fprintf(&b, `<a:alpha val="%d"/>`, int(math.Round(r.Alpha*100000)))
	}
	b.WriteString(`</a:srgbClr></a:solidFill>`)
	if sh := r.Shadow; sh != nil && pptxHexColor.MatchString(sh.Color) && sh.Alpha > 0 {
		dir := math.Mod(math.Atan2(sh.Y, sh.X)*180/math.Pi+360, 360)
		fmt.Fprintf(&b, `<a:effectLst><a:outerShdw blurRad="%d" dist="%d" dir="%d" algn="ctr" rotWithShape="0"><a:srgbClr val="%s"><a:alpha val="%d"/></a:srgbClr></a:outerShdw></a:effectLst>`,
			maxInt(emu(sh.Blur, scale), 0), emu(math.Hypot(sh.X, sh.Y), scale), int(math.Round(dir*60000)), strings.ToUpper(sh.Color), int(math.Round(min(sh.Alpha, 1)*100000)))
	}
	font := r.Font
	if font == "" {
		font = "Arial"
	}
	escFont := pptxEsc(font)
	b.WriteString(`<a:latin typeface="` + escFont + `"/><a:ea typeface="` + escFont + `"/><a:cs typeface="` + escFont + `"/>`)
	if linkRID != "" && tag == "rPr" {
		b.WriteString(hlinkXML(r.Href, linkRID, true))
	}
	b.WriteString(`</a:` + tag + `>`)
	return b.String()
}

// hlinkXML is a link to an address or to a slide. The words of a link keep their colour (words) instead of the theme's.
func hlinkXML(href, rid string, words bool) string {
	action, keep := "", ""
	if strings.HasPrefix(href, "#") {
		action = ` action="ppaction://hlinksldjump"`
	}
	if words {
		keep = `<a:extLst><a:ext uri="{A12FA001-AC4F-418D-AE19-62706E023703}"><ahyp:hlinkClr xmlns:ahyp="http://schemas.microsoft.com/office/drawing/2018/hyperlinkcolor" val="tx"/></a:ext></a:extLst>`
	}
	return `<a:hlinkClick r:id="` + rid + `"` + action + `>` + keep + `</a:hlinkClick>`
}

// alignment is the paragraph's alignment, one of the four the format has; anything else is left.
func (t pptxText) alignment() string {
	switch t.Align {
	case "ctr", "r", "just":
		return t.Align
	}
	return "l"
}

var pptxHexColor = regexp.MustCompile(`^[0-9A-Fa-f]{6}$`)

func (t pptxText) xml(id int, scale float64, lang string, linkRIDs map[string]string) string {
	var b strings.Builder
	w := t.W
	wrap := "none"
	if t.Wrap {
		wrap = "square"
		w = t.W * 1.05
	}
	x := t.X
	switch t.alignment() {
	case "ctr":
		x -= (w - t.W) / 2
	case "r":
		x -= w - t.W
	}
	fmt.Fprintf(&b, `<p:sp><p:nvSpPr><p:cNvPr id="%d" name="Text %d"/><p:cNvSpPr txBox="1"/><p:nvPr/></p:nvSpPr>`, id, id-2)
	fmt.Fprintf(&b, `<p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:noFill/></p:spPr>`,
		emu(x, scale), emu(t.Y, scale), maxInt(emu(w, scale), 1), maxInt(emu(t.H, scale), 1))
	fmt.Fprintf(&b, `<p:txBody><a:bodyPr wrap="%s" lIns="0" tIns="0" rIns="0" bIns="0" rtlCol="0" anchor="t"><a:noAutofit/></a:bodyPr><a:lstStyle/>`, wrap)
	align := t.alignment()
	fmt.Fprintf(&b, `<a:p><a:pPr marL="0" indent="%d" algn="%s">`, emu(t.Indent, scale), align)
	if t.LineH > 0 {
		fmt.Fprintf(&b, `<a:lnSpc><a:spcPts val="%d"/></a:lnSpc>`, int(math.Round(t.LineH*scale/12700*100)))
	}
	b.WriteString(`<a:spcBef><a:spcPts val="0"/></a:spcBef><a:spcAft><a:spcPts val="0"/></a:spcAft><a:buNone/></a:pPr>`)
	var last pptxRun
	for _, r := range t.Runs {
		if !r.Br && !pptxHexColor.MatchString(r.Color) {
			// A colour the format cannot hold is not written into it; the run is left out.
			continue
		}
		if r.Br {
			if last.Size == 0 {
				continue
			}
			b.WriteString(`<a:br>` + last.props("rPr", scale, lang, "") + `</a:br>`)
			continue
		}
		last = r
		linkRID := ""
		if r.Href != "" {
			linkRID = linkRIDs[r.Href]
		}
		b.WriteString(`<a:r>` + r.props("rPr", scale, lang, linkRID) + `<a:t>` + pptxEsc(r.Text) + `</a:t></a:r>`)
	}
	if last.Size > 0 {
		b.WriteString(last.props("endParaRPr", scale, lang, ""))
	}
	b.WriteString(`</a:p></p:txBody></p:sp>`)
	return b.String()
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

const pptxGroupHead = `<p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr>` +
	`<p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr>`

func pptxRoot(tag string) string {
	return pptxXMLHeader + `<p:` + tag + ` xmlns:a="` + pptxNSa + `" xmlns:r="` + pptxNSr + `" xmlns:p="` + pptxNSp + `"`
}

type pptxVideoRelIDs struct {
	poster string
	video  string
	media  string
}

type pptxAnimItem struct {
	shapeID  int
	step     int
	motion   string
	delayMs  int
	isVideo  bool
	autoplay bool
	loop     bool
	muted    bool
}

func slideTransitionXML(tr string) string {
	switch strings.ToLower(strings.TrimSpace(tr)) {
	case "fade":
		return `<p:transition spd="med"><p:fade/></p:transition>`
	case "slide":
		return `<p:transition spd="med"><p:push dir="l"/></p:transition>`
	case "zoom":
		return `<p:transition spd="med"><p:zoom dir="in"/></p:transition>`
	case "lift":
		return `<p:transition spd="med"><p:push dir="u"/></p:transition>`
	default:
		return ""
	}
}

func entranceEffectXML(nextTnID *int, spID int, motion string, nodeType string, delayMs int) string {
	id := func() int {
		v := *nextTnID
		*nextTnID++
		return v
	}
	if delayMs < 0 {
		delayMs = 0
	}
	// Map Sinopia data-motion values to PowerPoint OOXML entrance presets.
	presetID, subtype, dur := 10, 0, 450 // Fade
	switch strings.ToLower(strings.TrimSpace(motion)) {
	case "rise":
		presetID, subtype, dur = 2, 4, 500 // Fly In from bottom
	case "left":
		presetID, subtype, dur = 2, 8, 480 // Fly In from left
	case "right":
		presetID, subtype, dur = 2, 2, 480 // Fly In from right
	case "scale", "zoom":
		presetID, subtype, dur = 23, 16, 480 // Zoom in
	case "fade", "blur", "":
		presetID, subtype, dur = 10, 0, 450 // Fade
	}
	p1, p2, p3, p4, p5 := id(), id(), id(), id(), id()
	var b strings.Builder
	fmt.Fprintf(&b, `<p:par><p:cTn id="%d" fill="hold"><p:stCondLst><p:cond delay="0"/></p:stCondLst><p:childTnLst>`, p1)
	fmt.Fprintf(&b, `<p:par><p:cTn id="%d" presetID="%d" presetClass="entr" presetSubtype="%d" fill="hold" nodeType="%s">`, p2, presetID, subtype, nodeType)
	fmt.Fprintf(&b, `<p:stCondLst><p:cond delay="%d"/></p:stCondLst><p:childTnLst>`, delayMs)
	// Make shape visible at start of entrance animation.
	fmt.Fprintf(&b, `<p:set><p:cBhvr><p:cTn id="%d" dur="1" fill="hold"><p:stCondLst><p:cond delay="0"/></p:stCondLst></p:cTn>`+
		`<p:tgtEl><p:spTgt spid="%d"/></p:tgtEl><p:attrNameLst><p:attrName>style.visibility</p:attrName></p:attrNameLst></p:cBhvr>`+
		`<p:to><p:strVal val="visible"/></p:to></p:set>`, p3, spID)
	// Visual entrance behavior.
	switch presetID {
	case 2: // Fly In (translate + fade)
		fromX, fromY := "#ppt_x", "#ppt_y"
		switch subtype {
		case 4: // from bottom
			fromY = "#ppt_y+0.04"
		case 8: // from left
			fromX = "#ppt_x-0.05"
		case 2: // from right
			fromX = "#ppt_x+0.05"
		}
		fmt.Fprintf(&b, `<p:animEffect transition="in" filter="fade"><p:cBhvr><p:cTn id="%d" dur="%d"/><p:tgtEl><p:spTgt spid="%d"/></p:tgtEl></p:cBhvr></p:animEffect>`, p4, dur, spID)
		if fromY != "#ppt_y" {
			fmt.Fprintf(&b, `<p:anim calcmode="lin" valueType="num"><p:cBhvr additive="base"><p:cTn id="%d" dur="%d" fill="hold"/><p:tgtEl><p:spTgt spid="%d"/></p:tgtEl>`+
				`<p:attrNameLst><p:attrName>ppt_y</p:attrName></p:attrNameLst></p:cBhvr><p:tavLst><p:tav tm="0"><p:val><p:strVal val="%s"/></p:val></p:tav><p:tav tm="100000"><p:val><p:strVal val="#ppt_y"/></p:val></p:tav></p:tavLst></p:anim>`,
				p5, dur, spID, fromY)
		} else {
			fmt.Fprintf(&b, `<p:anim calcmode="lin" valueType="num"><p:cBhvr additive="base"><p:cTn id="%d" dur="%d" fill="hold"/><p:tgtEl><p:spTgt spid="%d"/></p:tgtEl>`+
				`<p:attrNameLst><p:attrName>ppt_x</p:attrName></p:attrNameLst></p:cBhvr><p:tavLst><p:tav tm="0"><p:val><p:strVal val="%s"/></p:val></p:tav><p:tav tm="100000"><p:val><p:strVal val="#ppt_x"/></p:val></p:tav></p:tavLst></p:anim>`,
				p5, dur, spID, fromX)
		}
	case 23: // Zoom
		fmt.Fprintf(&b, `<p:animEffect transition="in" filter="fade"><p:cBhvr><p:cTn id="%d" dur="%d"/><p:tgtEl><p:spTgt spid="%d"/></p:tgtEl></p:cBhvr></p:animEffect>`, p4, dur, spID)
		fmt.Fprintf(&b, `<p:animScale><p:cBhvr><p:cTn id="%d" dur="%d" fill="hold"/><p:tgtEl><p:spTgt spid="%d"/></p:tgtEl></p:cBhvr><p:from x="92000" y="92000"/><p:to x="100000" y="100000"/></p:animScale>`, p5, dur, spID)
	default: // Fade
		_ = p5
		fmt.Fprintf(&b, `<p:animEffect transition="in" filter="fade"><p:cBhvr><p:cTn id="%d" dur="%d"/><p:tgtEl><p:spTgt spid="%d"/></p:tgtEl></p:cBhvr></p:animEffect>`, p4, dur, spID)
	}
	b.WriteString(`</p:childTnLst></p:cTn></p:par></p:childTnLst></p:cTn></p:par>`)
	return b.String()
}

func slideTimingXML(items []pptxAnimItem) string {
	var videos []pptxAnimItem
	var autoAnims []pptxAnimItem
	stepGroups := map[int][]pptxAnimItem{}
	for _, it := range items {
		if it.isVideo {
			videos = append(videos, it)
			if it.autoplay && it.step == 0 {
				autoAnims = append(autoAnims, it)
			} else if it.step > 0 {
				stepGroups[it.step] = append(stepGroups[it.step], it)
			}
			continue
		}
		if it.step > 0 {
			stepGroups[it.step] = append(stepGroups[it.step], it)
		} else if it.motion != "" || it.delayMs > 0 {
			autoAnims = append(autoAnims, it)
		}
	}
	if len(videos) == 0 && len(autoAnims) == 0 && len(stepGroups) == 0 {
		return ""
	}

	nextID := 3 // 1=tmRoot, 2=mainSeq
	id := func() int {
		v := nextID
		nextID++
		return v
	}

	var mainSeq strings.Builder
	// 1. Automatic on-entry animations & autoplay videos (step == 0).
	if len(autoAnims) > 0 {
		sort.SliceStable(autoAnims, func(i, j int) bool { return autoAnims[i].delayMs < autoAnims[j].delayMs })
		groupID := id()
		fmt.Fprintf(&mainSeq, `<p:par><p:cTn id="%d" fill="hold"><p:stCondLst><p:cond delay="0"/></p:stCondLst><p:childTnLst>`, groupID)
		for _, it := range autoAnims {
			if it.isVideo {
				p1, p2, p3 := id(), id(), id()
				fmt.Fprintf(&mainSeq, `<p:par><p:cTn id="%d" fill="hold"><p:stCondLst><p:cond delay="0"/></p:stCondLst><p:childTnLst>`+
					`<p:par><p:cTn id="%d" presetID="1" presetClass="mediacall" presetSubtype="0" fill="hold" nodeType="withEffect">`+
					`<p:stCondLst><p:cond delay="%d"/></p:stCondLst><p:childTnLst>`+
					`<p:cmd type="call" cmd="playFrom(0.0)"><p:cBhvr><p:cTn id="%d" dur="1" fill="hold"/><p:tgtEl><p:spTgt spid="%d"/></p:tgtEl></p:cBhvr></p:cmd>`+
					`</p:childTnLst></p:cTn></p:par></p:childTnLst></p:cTn></p:par>`, p1, p2, maxInt(it.delayMs, 0), p3, it.shapeID)
			} else {
				mainSeq.WriteString(entranceEffectXML(&nextID, it.shapeID, it.motion, "withEffect", it.delayMs))
			}
		}
		mainSeq.WriteString(`</p:childTnLst></p:cTn></p:par>`)
	}

	// 2. Click-triggered step groups (data-step="1", "2", ...).
	if len(stepGroups) > 0 {
		steps := make([]int, 0, len(stepGroups))
		for s := range stepGroups {
			steps = append(steps, s)
		}
		sort.Ints(steps)
		for _, step := range steps {
			group := stepGroups[step]
			groupID := id()
			fmt.Fprintf(&mainSeq, `<p:par><p:cTn id="%d" fill="hold"><p:stCondLst><p:cond delay="indefinite"/></p:stCondLst><p:childTnLst>`, groupID)
			for idx, it := range group {
				nt := "withEffect"
				if idx == 0 {
					nt = "clickEffect"
				}
				if it.isVideo {
					p1, p2, p3 := id(), id(), id()
					fmt.Fprintf(&mainSeq, `<p:par><p:cTn id="%d" fill="hold"><p:stCondLst><p:cond delay="0"/></p:stCondLst><p:childTnLst>`+
						`<p:par><p:cTn id="%d" presetID="1" presetClass="mediacall" presetSubtype="0" fill="hold" nodeType="%s">`+
						`<p:stCondLst><p:cond delay="%d"/></p:stCondLst><p:childTnLst>`+
						`<p:cmd type="call" cmd="playFrom(0.0)"><p:cBhvr><p:cTn id="%d" dur="1" fill="hold"/><p:tgtEl><p:spTgt spid="%d"/></p:tgtEl></p:cBhvr></p:cmd>`+
						`</p:childTnLst></p:cTn></p:par></p:childTnLst></p:cTn></p:par>`, p1, p2, nt, maxInt(it.delayMs, 0), p3, it.shapeID)
				} else {
					mainSeq.WriteString(entranceEffectXML(&nextID, it.shapeID, it.motion, nt, it.delayMs))
				}
			}
			mainSeq.WriteString(`</p:childTnLst></p:cTn></p:par>`)
		}
	}

	var b strings.Builder
	b.WriteString(`<p:timing><p:tnLst><p:par><p:cTn id="1" dur="indefinite" restart="never" nodeType="tmRoot"><p:childTnLst>`)
	if mainSeq.Len() > 0 {
		b.WriteString(`<p:seq concurrent="1" nextAc="seek"><p:cTn id="2" dur="indefinite" nodeType="mainSeq"><p:childTnLst>`)
		b.WriteString(mainSeq.String())
		b.WriteString(`</p:childTnLst></p:cTn><p:prevCondLst><p:cond evt="onPrev" delay="0"><p:tgtEl><p:sldTgt/></p:tgtEl></p:cond></p:prevCondLst>` +
			`<p:nextCondLst><p:cond evt="onNext" delay="0"><p:tgtEl><p:sldTgt/></p:tgtEl></p:cond></p:nextCondLst></p:seq>`)
	}
	// Media nodes for every video on the slide (controls mute, loop, and click playback).
	for _, v := range videos {
		attrs := `vol="80000"`
		if v.muted {
			attrs += ` mute="1"`
		}
		repeat := ""
		if v.loop {
			repeat = ` repeatCount="indefinite"`
		}
		fmt.Fprintf(&b, `<p:video><p:cMediaNode %s><p:cTn id="%d" fill="hold"%s><p:stCondLst><p:cond delay="indefinite"/></p:stCondLst></p:cTn><p:tgtEl><p:spTgt spid="%d"/></p:tgtEl></p:cMediaNode></p:video>`,
			attrs, id(), repeat, v.shapeID)
	}
	b.WriteString(`</p:childTnLst></p:cTn></p:par></p:tnLst></p:timing>`)
	return b.String()
}

func (d pptxDeck) slideXML(s pptxSlide, scale float64, cx, cy int, imgRels []string, vidRels []pptxVideoRelIDs, linkRIDs map[string]string) string {
	var b strings.Builder
	b.WriteString(pptxRoot("sld") + `><p:cSld name="` + pptxEsc(s.Title) + `">`)
	if pptxHexColor.MatchString(s.Back) {
		b.WriteString(`<p:bg><p:bgPr><a:solidFill><a:srgbClr val="` + s.Back + `"/></a:solidFill><a:effectLst/></p:bgPr></p:bg>`)
	}
	b.WriteString(`<p:spTree>` + pptxGroupHead)
	at := [4]int{0, 0, cx, cy}
	if s.At != [4]float64{} {
		for i, v := range s.At {
			at[i] = emu(v, scale)
		}
	}
	fmt.Fprintf(&b, `<p:pic><p:nvPicPr><p:cNvPr id="2" name="Slide picture" descr="%s"/><p:cNvPicPr><a:picLocks noChangeAspect="1"/></p:cNvPicPr><p:nvPr/></p:nvPicPr>`+
		`<p:blipFill><a:blip r:embed="rId2"/><a:stretch><a:fillRect/></a:stretch></p:blipFill>`+
		`<p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr></p:pic>`,
		pptxEsc(s.Title), at[0], at[1], at[2], at[3])
	nextID := 3
	var anims []pptxAnimItem

	// Pictures of the slide's steps and animated images, under its videos; what covers a video, over them.
	images := func(over bool) {
		for i, img := range s.Images {
			if i >= len(imgRels) || img.Over != over {
				continue
			}
			shapeID := nextID
			nextID++
			name := img.Name
			if name == "" {
				name = fmt.Sprintf("Image %d", i+1)
			}
			fmt.Fprintf(&b, `<p:pic><p:nvPicPr><p:cNvPr id="%d" name="%s"/><p:cNvPicPr><a:picLocks noChangeAspect="1"/></p:cNvPicPr><p:nvPr/></p:nvPicPr>`+
				`<p:blipFill><a:blip r:embed="%s"/>%s</p:blipFill>`+
				`<p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm>%s</p:spPr></p:pic>`,
				shapeID, pptxEsc(name), imgRels[i], img.fill(),
				emu(img.X, scale), emu(img.Y, scale), maxInt(emu(img.W, scale), 1), maxInt(emu(img.H, scale), 1), img.geometry(img.W, img.H))
			if img.Step > 0 || img.Motion != "" || img.DelayMs > 0 {
				anims = append(anims, pptxAnimItem{shapeID: shapeID, step: img.Step, motion: img.Motion, delayMs: img.DelayMs})
			}
		}
	}
	images(false)

	// Embedded videos.
	for i, v := range s.Videos {
		if i >= len(vidRels) {
			break
		}
		shapeID := nextID
		nextID++
		name := v.Name
		if name == "" {
			name = fmt.Sprintf("Video %d", i+1)
		}
		r := vidRels[i]
		fmt.Fprintf(&b, `<p:pic><p:nvPicPr><p:cNvPr id="%d" name="%s"><a:hlinkClick r:id="" action="ppaction://media"/></p:cNvPr>`+
			`<p:cNvPicPr><a:picLocks noChangeAspect="1"/></p:cNvPicPr>`+
			`<p:nvPr><a:videoFile r:link="%s"/><p:extLst><p:ext uri="{DAA4B4D4-6D71-4841-9C94-3DE7FCFB9230}"><p14:media xmlns:p14="%s" r:embed="%s"/></p:ext></p:extLst></p:nvPr></p:nvPicPr>`+
			`<p:blipFill><a:blip r:embed="%s"/>%s</p:blipFill>`+
			`<p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm>%s</p:spPr></p:pic>`,
			shapeID, pptxEsc(name), r.video, pptxNSp14, r.media, r.poster, v.fill(),
			emu(v.X, scale), emu(v.Y, scale), maxInt(emu(v.W, scale), 1), maxInt(emu(v.H, scale), 1), v.geometry(v.W, v.H))
		anims = append(anims, pptxAnimItem{
			shapeID: shapeID, step: v.Step, delayMs: v.DelayMs,
			isVideo: true, autoplay: v.Autoplay, loop: v.Loop, muted: v.Muted,
		})
	}

	images(true)

	// Links that are not words: see-through places to press, under the text boxes.
	for i, l := range s.Links {
		rid := linkRIDs[l.Href]
		if rid == "" {
			continue
		}
		fmt.Fprintf(&b, `<p:sp><p:nvSpPr><p:cNvPr id="%d" name="Link %d">%s</p:cNvPr><p:cNvSpPr/><p:nvPr/></p:nvSpPr>`+
			`<p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom>`+
			`<a:solidFill><a:srgbClr val="FFFFFF"><a:alpha val="0"/></a:srgbClr></a:solidFill><a:ln><a:noFill/></a:ln></p:spPr></p:sp>`,
			nextID, i+1, hlinkXML(l.Href, rid, false), emu(l.X, scale), emu(l.Y, scale), maxInt(emu(l.W, scale), 1), maxInt(emu(l.H, scale), 1))
		nextID++
	}

	// Editable text boxes.
	texts := s.Texts
	if len(texts) > pptxMaxBoxes {
		texts = texts[:pptxMaxBoxes]
	}
	for _, t := range texts {
		shapeID := nextID
		nextID++
		b.WriteString(t.xml(shapeID, scale, d.lang(), linkRIDs))
		if t.Step > 0 || t.Motion != "" || t.DelayMs > 0 {
			anims = append(anims, pptxAnimItem{shapeID: shapeID, step: t.Step, motion: t.Motion, delayMs: t.DelayMs})
		}
	}

	b.WriteString(`</p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr>`)
	b.WriteString(slideTransitionXML(s.Transition))
	b.WriteString(slideTimingXML(anims))
	b.WriteString(`</p:sld>`)
	return b.String()
}

func (d pptxDeck) lang() string {
	if d.Lang != "" {
		return d.Lang
	}
	return "en-US"
}

func notesXML(notes, lang string) string {
	var b strings.Builder
	b.WriteString(pptxRoot("notes") + `><p:cSld><p:spTree>` + pptxGroupHead)
	b.WriteString(`<p:sp><p:nvSpPr><p:cNvPr id="2" name="Slide Image Placeholder 1"/><p:cNvSpPr><a:spLocks noGrp="1" noRot="1" noChangeAspect="1"/></p:cNvSpPr>` +
		`<p:nvPr><p:ph type="sldImg"/></p:nvPr></p:nvSpPr><p:spPr/></p:sp>`)
	b.WriteString(`<p:sp><p:nvSpPr><p:cNvPr id="3" name="Notes Placeholder 2"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr>` +
		`<p:nvPr><p:ph type="body" idx="1"/></p:nvPr></p:nvSpPr><p:spPr/><p:txBody><a:bodyPr/><a:lstStyle/>`)
	for _, ln := range strings.Split(strings.ReplaceAll(notes, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(ln) == "" {
			b.WriteString(`<a:p><a:endParaRPr lang="` + pptxEsc(lang) + `"/></a:p>`)
			continue
		}
		b.WriteString(`<a:p><a:r><a:rPr lang="` + pptxEsc(lang) + `" dirty="0"/><a:t>` + pptxEsc(ln) + `</a:t></a:r></a:p>`)
	}
	b.WriteString(`</p:txBody></p:sp></p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:notes>`)
	return b.String()
}

const clrMap = `<p:clrMap bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"/>`

func textStyleLevel1() string {
	return `<a:lvl1pPr marL="0" algn="l" defTabSz="914400" rtl="0" eaLnBrk="1" latinLnBrk="0" hangingPunct="1"><a:defRPr sz="1800" kern="1200">` +
		`<a:solidFill><a:schemeClr val="tx1"/></a:solidFill><a:latin typeface="+mn-lt"/><a:ea typeface="+mn-ea"/><a:cs typeface="+mn-cs"/></a:defRPr></a:lvl1pPr>`
}

func masterXML() string {
	return pptxRoot("sldMaster") + `><p:cSld><p:bg><p:bgRef idx="1001"><a:schemeClr val="bg1"/></p:bgRef></p:bg><p:spTree>` + pptxGroupHead + `</p:spTree></p:cSld>` +
		clrMap + `<p:sldLayoutIdLst><p:sldLayoutId id="2147483649" r:id="rId1"/></p:sldLayoutIdLst>` +
		`<p:txStyles><p:titleStyle>` + textStyleLevel1() + `</p:titleStyle><p:bodyStyle>` + textStyleLevel1() + `</p:bodyStyle><p:otherStyle>` +
		textStyleLevel1() + `</p:otherStyle></p:txStyles></p:sldMaster>`
}

func layoutXML() string {
	return pptxRoot("sldLayout") + ` type="blank" preserve="1"><p:cSld name="Blank"><p:spTree>` + pptxGroupHead + `</p:spTree></p:cSld>` +
		`<p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:sldLayout>`
}

func notesMasterXML() string {
	return pptxRoot("notesMaster") + `><p:cSld><p:bg><p:bgRef idx="1001"><a:schemeClr val="bg1"/></p:bgRef></p:bg><p:spTree>` + pptxGroupHead +
		`<p:sp><p:nvSpPr><p:cNvPr id="2" name="Slide Image Placeholder 1"/><p:cNvSpPr><a:spLocks noGrp="1" noRot="1" noChangeAspect="1"/></p:cNvSpPr>` +
		`<p:nvPr><p:ph type="sldImg" idx="2"/></p:nvPr></p:nvSpPr><p:spPr><a:xfrm><a:off x="685800" y="1143000"/><a:ext cx="5486400" cy="3086100"/></a:xfrm>` +
		`<a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:noFill/><a:ln w="12700"><a:solidFill><a:prstClr val="black"/></a:solidFill></a:ln></p:spPr></p:sp>` +
		`<p:sp><p:nvSpPr><p:cNvPr id="3" name="Notes Placeholder 2"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr><p:ph type="body" sz="quarter" idx="3"/></p:nvPr></p:nvSpPr>` +
		`<p:spPr><a:xfrm><a:off x="685800" y="4400550"/><a:ext cx="5486400" cy="3600450"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr>` +
		`<p:txBody><a:bodyPr vert="horz" lIns="91440" tIns="45720" rIns="91440" bIns="45720" rtlCol="0"/><a:lstStyle/><a:p><a:pPr lvl="0"/><a:r><a:rPr lang="en-US"/><a:t>Notes</a:t></a:r></a:p></p:txBody></p:sp>` +
		`</p:spTree></p:cSld>` + clrMap + `<p:notesStyle>` + textStyleLevel1() + `</p:notesStyle></p:notesMaster>`
}

func themeHex(v, fallback string) string {
	s := strings.TrimPrefix(strings.TrimSpace(v), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if pptxHexColor.MatchString(s) {
		return strings.ToUpper(s)
	}
	return fallback
}

func themeXML(spec pptxThemeSpec) string {
	name := pptxEsc(spec.Name)
	if name == "" {
		name = "Deck"
	}
	major := pptxEsc(spec.Major)
	if major == "" {
		major = "Arial"
	}
	minor := pptxEsc(spec.Minor)
	if minor == "" {
		minor = major
	}
	dk1 := themeHex(spec.DK1, "000000")
	lt1 := themeHex(spec.LT1, "FFFFFF")
	dk2 := themeHex(spec.DK2, "44546A")
	lt2 := themeHex(spec.LT2, "E7E6E6")
	acc1 := themeHex(spec.Accent1, "4472C4")
	acc2 := themeHex(spec.Accent2, "ED7D31")
	acc3 := themeHex(spec.Accent3, "A5A5A5")
	acc4 := themeHex(spec.Accent4, "FFC000")
	acc5 := themeHex(spec.Accent5, "5B9BD5")
	acc6 := themeHex(spec.Accent6, "70AD47")

	fill := `<a:solidFill><a:schemeClr val="phClr"/></a:solidFill>`
	grad := `<a:gradFill rotWithShape="1"><a:gsLst><a:gs pos="0"><a:schemeClr val="phClr"><a:tint val="50000"/></a:schemeClr></a:gs>` +
		`<a:gs pos="100000"><a:schemeClr val="phClr"><a:shade val="90000"/></a:schemeClr></a:gs></a:gsLst><a:lin ang="5400000" scaled="0"/></a:gradFill>`
	ln := func(w int) string {
		return fmt.Sprintf(`<a:ln w="%d" cap="flat" cmpd="sng" algn="ctr"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:prstDash val="solid"/><a:miter lim="800000"/></a:ln>`, w)
	}
	eff := `<a:effectStyle><a:effectLst/></a:effectStyle>`
	clr := func(tag, val string) string { return `<a:` + tag + `><a:srgbClr val="` + val + `"/></a:` + tag + `>` }
	return pptxXMLHeader + `<a:theme xmlns:a="` + pptxNSa + `" name="` + name + `"><a:themeElements><a:clrScheme name="` + name + `">` +
		`<a:dk1><a:sysClr val="windowText" lastClr="` + dk1 + `"/></a:dk1><a:lt1><a:sysClr val="window" lastClr="` + lt1 + `"/></a:lt1>` +
		clr("dk2", dk2) + clr("lt2", lt2) + clr("accent1", acc1) + clr("accent2", acc2) + clr("accent3", acc3) +
		clr("accent4", acc4) + clr("accent5", acc5) + clr("accent6", acc6) + clr("hlink", acc1) + clr("folHlink", acc2) +
		`</a:clrScheme><a:fontScheme name="` + name + `"><a:majorFont><a:latin typeface="` + major + `"/><a:ea typeface="` + major + `"/><a:cs typeface="` + major + `"/></a:majorFont>` +
		`<a:minorFont><a:latin typeface="` + minor + `"/><a:ea typeface="` + minor + `"/><a:cs typeface="` + minor + `"/></a:minorFont></a:fontScheme>` +
		`<a:fmtScheme name="` + name + `"><a:fillStyleLst>` + fill + fill + grad + `</a:fillStyleLst><a:lnStyleLst>` + ln(6350) + ln(12700) + ln(19050) +
		`</a:lnStyleLst><a:effectStyleLst>` + eff + eff + eff + `</a:effectStyleLst><a:bgFillStyleLst>` + fill + fill + grad + `</a:bgFillStyleLst></a:fmtScheme>` +
		`</a:themeElements></a:theme>`
}

// writePPTX writes the presentation as a zip.
func writePPTX(out io.Writer, d pptxDeck) error {
	if d.W <= 0 || d.H <= 0 || len(d.Slides) == 0 {
		return fmt.Errorf("a presentation needs a size and a slide")
	}
	cx, cy := d.size()
	scale := float64(cx) / float64(d.W)
	zw := zip.NewWriter(out)
	// Every part is deflated: LibreOffice cannot read a stored part whose size is only in a trailing descriptor.
	put := func(name string, data []byte) error {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)})
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	str := func(name, data string) error { return put(name, []byte(data)) }

	var ct strings.Builder
	ct.WriteString(pptxXMLHeader + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="` + ctRels + `"/><Default Extension="xml" ContentType="application/xml"/><Default Extension="png" ContentType="image/png"/>`)
	mediaTypes := map[string]string{
		"mp4":     "video/mp4",
		"m4v":     "video/x-m4v",
		"mov":     "video/quicktime",
		"jpg":     "image/jpeg",
		"jpeg":    "image/jpeg",
		"gif":     "image/gif",
		"fntdata": "application/x-fontdata",
	}
	addedExt := map[string]bool{"png": true, "xml": true, "rels": true}
	addExt := func(ext string) {
		ext = strings.ToLower(ext)
		if ext == "" || addedExt[ext] {
			return
		}
		if mime, ok := mediaTypes[ext]; ok {
			ct.WriteString(`<Default Extension="` + ext + `" ContentType="` + mime + `"/>`)
			addedExt[ext] = true
		}
	}
	for _, s := range d.Slides {
		for _, img := range s.Images {
			addExt(img.Ext)
		}
		for _, v := range s.Videos {
			addExt(v.Ext)
			addExt(v.PosterExt)
		}
	}
	if len(d.Fonts) > 0 {
		addExt("fntdata")
	}
	over := func(part, typ string) {
		ct.WriteString(`<Override PartName="` + part + `" ContentType="` + typ + `"/>`)
	}
	over("/ppt/presentation.xml", ctMain+"presentation.main+xml")
	over("/ppt/slideMasters/slideMaster1.xml", ctMain+"slideMaster+xml")
	over("/ppt/slideLayouts/slideLayout1.xml", ctMain+"slideLayout+xml")
	over("/ppt/notesMasters/notesMaster1.xml", ctMain+"notesMaster+xml")
	over("/ppt/theme/theme1.xml", ctTheme)
	over("/ppt/theme/theme2.xml", ctTheme)
	over("/ppt/presProps.xml", ctMain+"presProps+xml")
	over("/ppt/viewProps.xml", ctMain+"viewProps+xml")
	over("/ppt/tableStyles.xml", ctMain+"tableStyles+xml")
	over("/docProps/core.xml", ctCore)
	over("/docProps/app.xml", ctApp)
	for i, s := range d.Slides {
		over(fmt.Sprintf("/ppt/slides/slide%d.xml", i+1), ctMain+"slide+xml")
		if strings.TrimSpace(s.Notes) != "" {
			over(fmt.Sprintf("/ppt/notesSlides/notesSlide%d.xml", i+1), ctMain+"notesSlide+xml")
		}
	}
	ct.WriteString(`</Types>`)
	if err := str("[Content_Types].xml", ct.String()); err != nil {
		return err
	}
	if err := str("_rels/.rels", relsXML([][3]string{
		{"rId1", pptxRelBase + "officeDocument", "ppt/presentation.xml"},
		{"rId2", "http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties", "docProps/core.xml"},
		{"rId3", pptxRelBase + "extended-properties", "docProps/app.xml"},
	})); err != nil {
		return err
	}
	now := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	if err := str("docProps/core.xml", pptxXMLHeader+`<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" `+
		`xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">`+
		`<dc:title>`+pptxEsc(d.Title)+`</dc:title><dcterms:created xsi:type="dcterms:W3CDTF">`+now+`</dcterms:created>`+
		`<dcterms:modified xsi:type="dcterms:W3CDTF">`+now+`</dcterms:modified></cp:coreProperties>`); err != nil {
		return err
	}
	if err := str("docProps/app.xml", pptxXMLHeader+`<Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/extended-properties">`+
		`<Application>harnessly</Application><Slides>`+strconv.Itoa(len(d.Slides))+`</Slides></Properties>`); err != nil {
		return err
	}

	presRels := [][3]string{
		{"rId1", pptxRelBase + "slideMaster", "slideMasters/slideMaster1.xml"},
		{"rId2", pptxRelBase + "notesMaster", "notesMasters/notesMaster1.xml"},
		{"rId3", pptxRelBase + "theme", "theme/theme1.xml"},
		{"rId4", pptxRelBase + "presProps", "presProps.xml"},
		{"rId5", pptxRelBase + "viewProps", "viewProps.xml"},
		{"rId6", pptxRelBase + "tableStyles", "tableStyles.xml"},
	}
	var ids strings.Builder
	for i := range d.Slides {
		rid := fmt.Sprintf("rId%d", 10+i)
		presRels = append(presRels, [3]string{rid, pptxRelBase + "slide", fmt.Sprintf("slides/slide%d.xml", i+1)})
		fmt.Fprintf(&ids, `<p:sldId id="%d" r:id="%s"/>`, 256+i, rid)
	}

	// Embedded fonts (<p:embeddedFontLst> + ppt/fonts/fontN.fntdata).
	var fontLst strings.Builder
	fontRelBase := 10 + len(d.Slides)
	fontIdx := 1
	if len(d.Fonts) > 0 {
		fontLst.WriteString(`<p:embeddedFontLst>`)
		for _, f := range d.Fonts {
			if f.Family == "" || (len(f.Regular) == 0 && len(f.Bold) == 0 && len(f.Italic) == 0 && len(f.BoldItalic) == 0) {
				continue
			}
			panoseAttr := ""
			if len(f.PANOSE) == 20 {
				panoseAttr = ` panose="` + pptxEsc(f.PANOSE) + `"`
			}
			fmt.Fprintf(&fontLst, `<p:embeddedFont><p:font typeface="%s"%s pitchFamily="34" charset="0"/>`, pptxEsc(f.Family), panoseAttr)
			addSlot := func(tag string, data []byte) error {
				if len(data) == 0 {
					return nil
				}
				rid := fmt.Sprintf("rId%d", fontRelBase)
				fontRelBase++
				target := fmt.Sprintf("fonts/font%d.fntdata", fontIdx)
				fontIdx++
				presRels = append(presRels, [3]string{rid, pptxRelBase + "font", target})
				fmt.Fprintf(&fontLst, `<p:%s r:id="%s"/>`, tag, rid)
				return put("ppt/"+target, data)
			}
			if err := addSlot("regular", f.Regular); err != nil {
				return err
			}
			if err := addSlot("bold", f.Bold); err != nil {
				return err
			}
			if err := addSlot("italic", f.Italic); err != nil {
				return err
			}
			if err := addSlot("boldItalic", f.BoldItalic); err != nil {
				return err
			}
			fontLst.WriteString(`</p:embeddedFont>`)
		}
		fontLst.WriteString(`</p:embeddedFontLst>`)
	}
	embedAttr := ""
	if fontIdx > 1 {
		embedAttr = ` embedTrueTypeFonts="1"`
	}
	if err := str("ppt/presentation.xml", pptxRoot("presentation")+` saveSubsetFonts="1"`+embedAttr+`><p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="rId1"/></p:sldMasterIdLst>`+
		`<p:notesMasterIdLst><p:notesMasterId r:id="rId2"/></p:notesMasterIdLst><p:sldIdLst>`+ids.String()+`</p:sldIdLst>`+
		fmt.Sprintf(`<p:sldSz cx="%d" cy="%d"/>`, cx, cy)+`<p:notesSz cx="6858000" cy="9144000"/>`+fontLst.String()+`</p:presentation>`); err != nil {
		return err
	}
	if err := str("ppt/_rels/presentation.xml.rels", relsXML(presRels)); err != nil {
		return err
	}
	if err := str("ppt/presProps.xml", pptxRoot("presentationPr")+`/>`); err != nil {
		return err
	}
	if err := str("ppt/viewProps.xml", pptxRoot("viewPr")+`/>`); err != nil {
		return err
	}
	if err := str("ppt/tableStyles.xml", pptxXMLHeader+`<a:tblStyleLst xmlns:a="`+pptxNSa+`" def="{5C22544A-7EE6-4342-B048-85BDC9FD1C3A}"/>`); err != nil {
		return err
	}
	deckTheme := pptxThemeSpec{Name: "Deck", Major: "Arial", Minor: "Arial"}
	if d.Theme != nil {
		deckTheme = *d.Theme
	}
	if err := str("ppt/theme/theme1.xml", themeXML(deckTheme)); err != nil {
		return err
	}
	if err := str("ppt/theme/theme2.xml", themeXML(pptxThemeSpec{Name: "Notes", Major: "Arial", Minor: "Arial"})); err != nil {
		return err
	}
	if err := str("ppt/slideMasters/slideMaster1.xml", masterXML()); err != nil {
		return err
	}
	if err := str("ppt/slideMasters/_rels/slideMaster1.xml.rels", relsXML([][3]string{
		{"rId1", pptxRelBase + "slideLayout", "../slideLayouts/slideLayout1.xml"},
		{"rId2", pptxRelBase + "theme", "../theme/theme1.xml"},
	})); err != nil {
		return err
	}
	if err := str("ppt/slideLayouts/slideLayout1.xml", layoutXML()); err != nil {
		return err
	}
	if err := str("ppt/slideLayouts/_rels/slideLayout1.xml.rels", relsXML([][3]string{
		{"rId1", pptxRelBase + "slideMaster", "../slideMasters/slideMaster1.xml"},
	})); err != nil {
		return err
	}
	if err := str("ppt/notesMasters/notesMaster1.xml", notesMasterXML()); err != nil {
		return err
	}
	if err := str("ppt/notesMasters/_rels/notesMaster1.xml.rels", relsXML([][3]string{
		{"rId1", pptxRelBase + "theme", "../theme/theme2.xml"},
	})); err != nil {
		return err
	}
	for i, s := range d.Slides {
		n := i + 1
		rels := []pptxRel{
			{ID: "rId1", Type: pptxRelBase + "slideLayout", Target: "../slideLayouts/slideLayout1.xml"},
			{ID: "rId2", Type: pptxRelBase + "image", Target: fmt.Sprintf("../media/image%d.png", n)},
		}
		nextRel := 3
		if strings.TrimSpace(s.Notes) != "" {
			rels = append(rels, pptxRel{ID: fmt.Sprintf("rId%d", nextRel), Type: pptxRelBase + "notesSlide", Target: fmt.Sprintf("../notesSlides/notesSlide%d.xml", n)})
			nextRel++
			if err := str(fmt.Sprintf("ppt/notesSlides/notesSlide%d.xml", n), notesXML(s.Notes, d.lang())); err != nil {
				return err
			}
			if err := str(fmt.Sprintf("ppt/notesSlides/_rels/notesSlide%d.xml.rels", n), relsXML([][3]string{
				{"rId1", pptxRelBase + "notesMaster", "../notesMasters/notesMaster1.xml"},
				{"rId2", pptxRelBase + "slide", fmt.Sprintf("../slides/slide%d.xml", n)},
			})); err != nil {
				return err
			}
		}

		// Overlay images (animated GIFs).
		var imgRels []string
		for ii, img := range s.Images {
			if len(img.Data) == 0 || img.Ext == "" {
				continue
			}
			imgFile := fmt.Sprintf("anim_%d_%d.%s", n, ii+1, strings.ToLower(img.Ext))
			rid := fmt.Sprintf("rId%d", nextRel)
			nextRel++
			rels = append(rels, pptxRel{ID: rid, Type: pptxRelBase + "image", Target: "../media/" + imgFile})
			imgRels = append(imgRels, rid)
			if err := put("ppt/media/"+imgFile, img.Data); err != nil {
				return err
			}
		}

		// Embedded videos.
		var vidRels []pptxVideoRelIDs
		for vi, v := range s.Videos {
			if len(v.Media) == 0 || v.Ext == "" {
				continue
			}
			posterExt := strings.ToLower(v.PosterExt)
			if posterExt == "" {
				posterExt = "png"
			}
			posterBytes := v.Poster
			if len(posterBytes) == 0 {
				posterBytes = s.Picture
				posterExt = "png"
			}
			vidFile := fmt.Sprintf("video_%d_%d.%s", n, vi+1, strings.ToLower(v.Ext))
			posterFile := fmt.Sprintf("video_poster_%d_%d.%s", n, vi+1, posterExt)
			pID := fmt.Sprintf("rId%d", nextRel)
			vID := fmt.Sprintf("rId%d", nextRel+1)
			mID := fmt.Sprintf("rId%d", nextRel+2)
			nextRel += 3
			rels = append(rels,
				pptxRel{ID: pID, Type: pptxRelBase + "image", Target: "../media/" + posterFile},
				pptxRel{ID: vID, Type: pptxRelBase + "video", Target: "../media/" + vidFile},
				pptxRel{ID: mID, Type: pptxRelMedia, Target: "../media/" + vidFile},
			)
			vidRels = append(vidRels, pptxVideoRelIDs{poster: pID, video: vID, media: mID})
			if err := put("ppt/media/"+vidFile, v.Media); err != nil {
				return err
			}
			if err := put("ppt/media/"+posterFile, posterBytes); err != nil {
				return err
			}
		}

		// Links: addresses, and slides of this deck.
		linkRIDs := map[string]string{}
		link := func(href string) {
			if _, exists := linkRIDs[href]; exists {
				return
			}
			rel := pptxRel{ID: fmt.Sprintf("rId%d", nextRel), Type: pptxRelBase + "hyperlink", Target: href, External: true}
			if to, ok := strings.CutPrefix(href, "#"); ok {
				at, err := strconv.Atoi(to)
				if err != nil || at < 1 || at > len(d.Slides) {
					return
				}
				rel = pptxRel{ID: rel.ID, Type: pptxRelBase + "slide", Target: fmt.Sprintf("slide%d.xml", at)}
			} else if !safePPTXHref(href) {
				return
			}
			nextRel++
			linkRIDs[href] = rel.ID
			rels = append(rels, rel)
		}
		for _, t := range s.Texts {
			for _, r := range t.Runs {
				link(r.Href)
			}
		}
		for _, l := range s.Links {
			link(l.Href)
		}

		if err := str(fmt.Sprintf("ppt/slides/slide%d.xml", n), d.slideXML(s, scale, cx, cy, imgRels, vidRels, linkRIDs)); err != nil {
			return err
		}
		if err := str(fmt.Sprintf("ppt/slides/_rels/slide%d.xml.rels", n), relsListXML(rels)); err != nil {
			return err
		}
		if err := put(fmt.Sprintf("ppt/media/image%d.png", n), s.Picture); err != nil {
			return err
		}
	}
	return zw.Close()
}
