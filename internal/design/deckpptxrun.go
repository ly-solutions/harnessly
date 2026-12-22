package design

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/ly-solutions/harnessly/internal/locale"
)

// PPTX export: each slide is opened in the browser, looping CSS mockups are captured as MP4 clips,
// <video> and animated GIF/WebP elements are extracted as live media, editable texts (with step/motion
// animations, hyperlinks, and exact colors) are measured and hidden without breaking currentColor,
// the background picture is taken, and all used web fonts are embedded as EOT (.fntdata).

func init() {
	RegisterDeckExporter(DeckExportPPTX, DeckExporter{Needs: []string{"chrome"}, Ext: "pptx", Run: runDeckPPTX})
}

// deckMeasure runs in a slide. It collects the blocks of text (a block is the text of an element and its inline
// children, or a run of text beside a block child), writes them down by their place, style, hyperlink, and
// animation attributes, and hides ONLY text glyphs (-webkit-text-fill-color: transparent) so that borders and
// currentColor SVGs remain intact in the background picture.
const deckMeasure = `(() => {
  const W = innerWidth, H = innerHeight;
  const GENERIC = new Set(['serif','sans-serif','monospace','cursive','fantasy','system-ui','ui-sans-serif','ui-serif','ui-monospace','ui-rounded','emoji','math','fangsong','-apple-system','blinkmacsystemfont']);
  const SKIP = new Set(['SCRIPT','STYLE','TEMPLATE','NOSCRIPT','HEAD','svg','CANVAS','VIDEO','AUDIO','IFRAME','INPUT','TEXTAREA','SELECT','OBJECT','EMBED','IMG','PICTURE']);
  const ctx = document.createElement('canvas').getContext('2d', { willReadFrequently: true });
  const colors = new Map();
  const rgba = (css) => {
    if (colors.has(css)) return colors.get(css);
    ctx.clearRect(0, 0, 1, 1);
    ctx.fillStyle = '#000';
    ctx.fillStyle = css;
    ctx.fillRect(0, 0, 1, 1);
    const d = ctx.getImageData(0, 0, 1, 1).data;
    const a = d[3] / 255;
    // Canvas2D getImageData already returns non-premultiplied RGB bytes (d[0..2]); do NOT divide by alpha again.
    const out = a === 0 ? { c: '000000', a: 0 } : {
      c: [0, 1, 2].map((i) => d[i].toString(16).padStart(2, '0')).join(''),
      a,
    };
    colors.set(css, out);
    return out;
  };
  const blocks = [];
  const mine = [];
  const cs = (el) => getComputedStyle(el);
  const rotated = (el) => {
    for (let n = el; n && n.nodeType === 1; n = n.parentElement) {
      const t = cs(n).transform;
      if (!t || t === 'none') continue;
      const m = t.match(/^matrix(3d)?\((.+)\)$/);
      if (!m) return true;
      const v = m[2].split(',').map(Number);
      if (m[1]) {
        if (Math.abs(v[0] - 1) > 1e-3 || Math.abs(v[5] - 1) > 1e-3 || Math.abs(v[1]) > 1e-3 || Math.abs(v[4]) > 1e-3 || Math.abs(v[2]) > 1e-3 || Math.abs(v[6]) > 1e-3) return true;
      } else if (Math.abs(v[0] - 1) > 1e-3 || Math.abs(v[3] - 1) > 1e-3 || Math.abs(v[1]) > 1e-3 || Math.abs(v[2]) > 1e-3) return true;
    }
    return false;
  };
  const opacity = (el) => {
    let o = 1;
    for (let n = el; n && n.nodeType === 1; n = n.parentElement) o *= Number(cs(n).opacity);
    return o;
  };
  const hidden = (el) => {
    for (let n = el; n && n.nodeType === 1; n = n.parentElement) {
      const s = cs(n);
      if (s.display === 'none' || s.visibility === 'hidden') return true;
    }
    return false;
  };
  const clipped = (el) => {
    for (let n = el, depth = 0; n && n.nodeType === 1 && depth < 6; n = n.parentElement, depth++) {
      const s = cs(n);
      if (s.webkitLineClamp && s.webkitLineClamp !== 'none') return true;
      if (s.textOverflow === 'ellipsis' && s.overflow !== 'visible') return true;
    }
    return false;
  };
  const isInline = (el) => {
    if (SKIP.has(el.tagName) || el.tagName === 'BR') return false;
    const d = cs(el).display;
    if (d !== 'inline') return false;
    for (const c of el.children) if (c.tagName !== 'BR' && !isInline(c)) return false;
    return true;
  };
  const preserves = (s) => /^pre/.test(s.whiteSpace) || s.whiteSpace === 'break-spaces';
  const transform = (text, s) => {
    switch (s.textTransform) {
      case 'uppercase': return text.toUpperCase();
      case 'lowercase': return text.toLowerCase();
      case 'capitalize': return text.replace(/(^|\s)(\S)/g, (m, a, b) => a + b.toUpperCase());
      default: return text;
    }
  };
  const family = (s) => {
    for (const raw of s.fontFamily.split(',')) {
      const f = raw.trim().replace(/^["']|["']$/g, '');
      if (f && !GENERIC.has(f.toLowerCase())) return f;
    }
    const g = s.fontFamily.toLowerCase();
    return g.includes('mono') ? 'Courier New' : g.includes('serif') && !g.includes('sans') ? 'Times New Roman' : null;
  };
  const animMeta = (el) => {
    let step = 0, motion = '', delayMs = 0;
    for (let n = el; n && n.nodeType === 1; n = n.parentElement) {
      if (!step && n.hasAttribute('data-step')) {
        const v = parseInt(n.getAttribute('data-step'), 10);
        if (v > 0 && v <= 200) step = v;
      }
      if (!motion && n.hasAttribute('data-motion')) {
        motion = (n.getAttribute('data-motion') || '').trim().toLowerCase();
      }
      if (!delayMs && n.hasAttribute('data-delay')) {
        const d = parseInt(n.getAttribute('data-delay'), 10);
        if (d > 0 && d <= 20) delayMs = d * 120;
      }
    }
    return { step, motion, delayMs };
  };
  const hrefOf = (el) => {
    for (let n = el; n && n.nodeType === 1; n = n.parentElement) {
      if (n.tagName === 'A' && n.hasAttribute('href')) {
        const h = (n.getAttribute('href') || '').trim();
        if (/^(https?:|mailto:)/i.test(h)) return h;
      }
    }
    return '';
  };
  const make = (nodes, owner) => {
    const runs = [];
    const styled = [];
    let spaceBefore = true;
    let skip = false;
    let maxStep = 0, blockMotion = '', blockDelay = 0;
    const push = (text, el) => {
      const s = cs(el);
      if (s.backgroundClip === 'text' || s.webkitBackgroundClip === 'text') { skip = true; return; }
      const col = rgba(s.webkitTextFillColor && s.webkitTextFillColor !== s.color ? s.webkitTextFillColor : s.color);
      const px = parseFloat(s.fontSize);
      const ls = parseFloat(s.letterSpacing);
      const am = animMeta(el);
      if (am.step > maxStep) maxStep = am.step;
      if (!blockMotion && am.motion) blockMotion = am.motion;
      if (!blockDelay && am.delayMs) blockDelay = am.delayMs;
      runs.push({
        t: text, sz: px, b: parseInt(s.fontWeight, 10) >= 600 || s.fontWeight === 'bold', i: /italic|oblique/.test(s.fontStyle),
        u: s.textDecorationLine.includes('underline'), s: s.textDecorationLine.includes('line-through'),
        c: col.c, a: col.a, f: family(s), spc: Number.isFinite(ls) ? ls : 0,
        href: hrefOf(el),
      });
      styled.push(el);
    };
    const walk = (node, parentEl) => {
      if (node.nodeType === 3) {
        const s = cs(parentEl);
        let text = node.data;
        if (preserves(s)) {
          text.split('\n').forEach((part, k) => {
            if (k > 0) { runs.push({ br: true }); spaceBefore = true; }
            if (part) { push(transform(part, s), parentEl); spaceBefore = false; }
          });
          return;
        }
        text = text.replace(/[ \t\r\n\f]+/g, ' ');
        if (spaceBefore && text.startsWith(' ')) text = text.slice(1);
        if (!text) return;
        spaceBefore = text.endsWith(' ');
        push(transform(text, s), parentEl);
      } else if (node.nodeType === 1) {
        if (node.tagName === 'BR') { runs.push({ br: true }); spaceBefore = true; return; }
        for (const c of node.childNodes) walk(c, node);
      }
    };
    for (const n of nodes) walk(n, owner);
    while (runs.length && runs[runs.length - 1].br) runs.pop();
    const last = runs[runs.length - 1];
    if (last && last.t) last.t = last.t.replace(/ +$/, '');
    if (skip || !runs.some((r) => r.t && r.t.trim())) return;
    const os = cs(owner);
    if (hidden(owner) || rotated(owner) || clipped(owner)) return;
    const op = opacity(owner);
    if (op < 0.05) return;
    const range = document.createRange();
    range.setStartBefore(nodes[0]);
    range.setEndAfter(nodes[nodes.length - 1]);
    const rects = [...range.getClientRects()].filter((r) => r.width > 0.5 && r.height > 0.5);
    if (!rects.length) return;
    const left = Math.min(...rects.map((r) => r.left)), top = Math.min(...rects.map((r) => r.top));
    const right = Math.max(...rects.map((r) => r.right)), bottom = Math.max(...rects.map((r) => r.bottom));
    if (right < 0 || bottom < 0 || left > W || top > H) return;
    const firstTop = rects.reduce((m, r) => Math.min(m, r.top), Infinity);
    const first = rects.filter((r) => Math.abs(r.top - firstTop) < 2);
    const h1 = Math.max(...first.map((r) => r.height));
    const lines = new Set(rects.map((r) => Math.round(r.top / 3))).size;
    const fs = parseFloat(os.fontSize);
    const lh = os.lineHeight === 'normal' ? fs * 1.2 : parseFloat(os.lineHeight);
    const align = { left: 'l', start: 'l', center: 'ctr', right: 'r', end: 'r', justify: 'just' }[os.textAlign] || 'l';
    if (runs.some((r) => r.a === 0)) return;
    for (const r of runs) if (r.t !== undefined) r.a = Math.round(r.a * op * 1000) / 1000;
    const om = animMeta(owner);
    const step = maxStep || om.step;
    const motion = blockMotion || om.motion;
    const delayMs = blockDelay || om.delayMs;
    blocks.push({
      x: left, y: firstTop - (lh - h1) / 2, w: right - left, h: bottom - top,
      align, lh, wrap: lines > 1 || (/pre|break/.test(os.whiteSpace) && runs.some((r) => r.br)),
      step, motion, delayMs, runs,
    });
    mine.push(...new Set(styled), owner);
  };
  const group = (parent) => {
    let cur = [];
    const flush = () => {
      if (cur.some((n) => n.nodeType === 1 || (n.nodeType === 3 && n.data.trim()))) make(cur, parent);
      cur = [];
    };
    for (const c of parent.childNodes) {
      if (c.nodeType === 3) cur.push(c);
      else if (c.nodeType === 1) {
        if (SKIP.has(c.tagName)) { flush(); continue; }
        if (c.tagName === 'BR' || isInline(c)) cur.push(c);
        else { flush(); group(c); }
      }
    }
    flush();
  };
  group(document.body);
  const limited = blocks.length > 400 ? [] : blocks;
  if (limited.length) {
    // Hide only text glyphs (-webkit-text-fill-color) so borders and currentColor SVGs stay visible in the background PNG.
    for (const el of new Set(mine)) {
      for (const [k, v] of [
        ['-webkit-text-fill-color', 'transparent'],
        ['text-shadow', 'none'],
        ['-webkit-text-stroke-color', 'transparent'],
        ['text-decoration-color', 'transparent'],
      ]) {
        el.style.setProperty(k, v, 'important');
      }
    }
  }
  return JSON.stringify(limited);
})()`

// deckMeasureFonts collects all @font-face rules from the slide's stylesheets with resolved URLs.
const deckMeasureFonts = `(() => {
  const out = [];
  const URL_RE = /url\(\s*(?:"([^"]*)"|'([^']*)'|([^)"'\s]+))\s*\)/g;
  const walk = (sheet, seen) => {
    if (!sheet || seen.has(sheet)) return;
    seen.add(sheet);
    let rules;
    try { rules = sheet.cssRules; } catch (_) { return; }
    const base = sheet.href || document.baseURI;
    for (const r of rules) {
      if (r instanceof CSSImportRule) { walk(r.styleSheet, seen); continue; }
      if (r instanceof CSSFontFaceRule) {
        const fam = (r.style.getPropertyValue('font-family') || '').trim().replace(/^["']|["']$/g, '');
        const weight = (r.style.getPropertyValue('font-weight') || 'normal').trim();
        const style = (r.style.getPropertyValue('font-style') || 'normal').trim();
        const src = r.style.getPropertyValue('src') || '';
        let m;
        while ((m = URL_RE.exec(src)) !== null) {
          const raw = m[1] ?? m[2] ?? m[3];
          if (!raw || raw.startsWith('data:')) continue;
          try {
            const abs = new URL(raw, base).href;
            out.push({ family: fam, weight, style, src: abs });
          } catch (_) {}
        }
      }
    }
  };
  const seen = new Set();
  for (const s of document.styleSheets) if (!s.disabled) walk(s, seen);
  for (const s of document.adoptedStyleSheets || []) walk(s, seen);
  return JSON.stringify(out);
})()`

// deckMeasureVideos waits briefly for videos to decode their first frame, collects their geometry and playback
// flags, and returns JSON.
const deckMeasureVideos = `(async () => {
  const vids = [...document.querySelectorAll('video')];
  await Promise.all(vids.map((el) => new Promise((ok) => {
    if (el.readyState >= 2) return ok();
    const done = () => ok();
    el.addEventListener('loadeddata', done, { once: true });
    el.addEventListener('error', done, { once: true });
    setTimeout(done, 2500);
    try { el.load(); } catch (_) {}
  })));
  const out = [];
  for (const el of vids) {
    const cs = getComputedStyle(el);
    if (cs.display === 'none' || cs.visibility === 'hidden' || parseFloat(cs.opacity) === 0) continue;
    const r = el.getBoundingClientRect();
    if (r.width < 2 || r.height < 2) continue;
    let src = el.getAttribute('src') || '';
    if (!src) {
      const s = el.querySelector('source[src]');
      if (s) src = s.getAttribute('src') || '';
    }
    if (!src && el.currentSrc) src = el.currentSrc;
    let posterData = '';
    try {
      if (el.videoWidth > 0 && el.videoHeight > 0) {
        const c = document.createElement('canvas');
        c.width = el.videoWidth;
        c.height = el.videoHeight;
        c.getContext('2d').drawImage(el, 0, 0, c.width, c.height);
        posterData = c.toDataURL('image/png');
      }
    } catch (_) {}
    let step = 0;
    for (let n = el; n && n.nodeType === 1; n = n.parentElement) {
      if (n.hasAttribute('data-step')) {
        const v = parseInt(n.getAttribute('data-step'), 10);
        if (v > 0 && v <= 200) { step = v; break; }
      }
    }
    out.push({
      x: r.left, y: r.top, w: r.width, h: r.height,
      src, poster: el.getAttribute('poster') || '', posterData,
      autoplay: el.hasAttribute('autoplay'),
      loop: el.hasAttribute('loop'),
      muted: el.hasAttribute('muted') || el.muted,
      controls: el.hasAttribute('controls'),
      step,
    });
  }
  return JSON.stringify(out);
})()`

// deckMeasureAnimImages collects visible <img> elements whose URL ends with .gif or .webp so animated ones
// can be extracted as live GIF overlays instead of being flattened into the slide's PNG.
const deckMeasureAnimImages = `(() => {
  const out = [];
  let idx = 0;
  for (const el of document.querySelectorAll('img[src]')) {
    const cs = getComputedStyle(el);
    if (cs.display === 'none' || cs.visibility === 'hidden' || parseFloat(cs.opacity) === 0) continue;
    const src = el.currentSrc || el.getAttribute('src') || '';
    if (!/\.(gif|webp)(?:[?#]|$)/i.test(src)) continue;
    const r = el.getBoundingClientRect();
    if (r.width < 2 || r.height < 2) continue;
    let step = 0;
    for (let n = el; n && n.nodeType === 1; n = n.parentElement) {
      if (n.hasAttribute('data-step')) {
        const v = parseInt(n.getAttribute('data-step'), 10);
        if (v > 0 && v <= 200) { step = v; break; }
      }
    }
    el.setAttribute('data-tk-anim-idx', String(idx));
    out.push({ x: r.left, y: r.top, w: r.width, h: r.height, src, alt: el.getAttribute('alt') || '', step });
    idx++;
  }
  return JSON.stringify(out);
})()`

// deckSlideTransition reads optional data-transition from the slide's DOM.
const deckSlideTransition = `(() => {
  const el = document.querySelector('[data-transition]');
  return el ? (el.getAttribute('data-transition') || '').trim().toLowerCase() : '';
})()`

// deckBlock is a block of text as deckMeasure writes it.
type deckBlock struct {
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	W       float64 `json:"w"`
	H       float64 `json:"h"`
	Align   string  `json:"align"`
	LH      float64 `json:"lh"`
	Wrap    bool    `json:"wrap"`
	Step    int     `json:"step"`
	Motion  string  `json:"motion"`
	DelayMs int     `json:"delayMs"`
	Runs    []struct {
		T    string  `json:"t"`
		Br   bool    `json:"br"`
		Sz   float64 `json:"sz"`
		B    bool    `json:"b"`
		I    bool    `json:"i"`
		U    bool    `json:"u"`
		S    bool    `json:"s"`
		C    string  `json:"c"`
		A    float64 `json:"a"`
		F    *string `json:"f"`
		Sp   float64 `json:"spc"`
		Href string  `json:"href"`
	} `json:"runs"`
}

func (b deckBlock) text() pptxText {
	t := pptxText{
		X: b.X, Y: b.Y, W: b.W, H: b.H,
		Align: b.Align, LineH: b.LH, Wrap: b.Wrap,
		Step: b.Step, Motion: b.Motion, DelayMs: b.DelayMs,
	}
	for _, r := range b.Runs {
		run := pptxRun{
			Text: r.T, Br: r.Br, Size: r.Sz,
			Bold: r.B, Italic: r.I, Underline: r.U, Strike: r.S,
			Color: r.C, Alpha: r.A, Spacing: r.Sp, Href: r.Href,
		}
		if r.F != nil {
			run.Font = *r.F
		}
		t.Runs = append(t.Runs, run)
	}
	return t
}

// pptxThemeFromDeck builds a pptxThemeSpec from the deck's saved theme variables and font choice.
func pptxThemeFromDeck(l *Library, artifact string) *pptxThemeSpec {
	s, err := l.ReadDeckSettings(artifact)
	if err != nil {
		return nil
	}
	spec := &pptxThemeSpec{Name: "Deck", Major: "Arial", Minor: "Arial"}
	for _, t := range DeckThemesOf(s) {
		if t.ID == s.Theme {
			if t.Name != "" {
				spec.Name = t.Name
			}
			v := t.Vars
			spec.LT1 = v["--deck-bg"]
			spec.DK1 = v["--deck-ink"]
			spec.LT2 = v["--deck-panel"]
			spec.DK2 = v["--deck-mute"]
			spec.Accent1 = v["--deck-acc"]
			spec.Accent2 = v["--deck-acc-ink"]
			spec.Accent3 = v["--deck-lilac"]
			spec.Accent4 = v["--deck-blue"]
			spec.Accent5 = v["--deck-mint"]
			spec.Accent6 = v["--deck-line"]
			break
		}
	}
	if IsKitFontID(s.Font) {
		if kf, ok := l.kitFont(s.Font); ok && kf.Family != "" {
			spec.Major, spec.Minor = kf.Family, kf.Family
		}
	} else if stack, ok := DeckFonts[s.Font]; ok {
		first := strings.TrimSpace(strings.Trim(strings.Split(stack, ",")[0], `"'`))
		if first != "" {
			spec.Major, spec.Minor = first, first
		}
	}
	return spec
}

func pointInAnyVideo(x, y float64, vids []pptxVideo, scale float64) bool {
	if scale == 0 {
		scale = 1
	}
	sx, sy := x*scale, y*scale
	for _, v := range vids {
		if sx >= v.X && sx <= v.X+v.W && sy >= v.Y && sy <= v.Y+v.H {
			return true
		}
	}
	return false
}

func runDeckPPTX(ctx context.Context, run DeckExportRun) error {
	slides, err := run.L.deckSlides(run.Artifact)
	if err != nil {
		return err
	}
	sh, err := run.L.newDeckShooter(run.Artifact)
	if err != nil {
		return err
	}
	defer sh.close()
	tab, err := sh.tab()
	if err != nil {
		return err
	}
	defer tab.close()
	title := ""
	if a := run.L.ReadArtifact(run.Artifact); a != nil {
		title = a.Title
	}
	deck := pptxDeck{
		Title: title,
		W:     slides[0].W,
		H:     slides[0].H,
		Lang:  locale.Pick("en-US", "ru-RU"),
		Theme: pptxThemeFromDeck(run.L, run.Artifact),
	}

	var allFontFaces []deckFontFaceDOM
	usedFonts := map[string]bool{}

	for i, sl := range slides {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := tab.open(sl, deckScale(sl.W)); err != nil {
			return fmt.Errorf("%s: %w", sl.Title, err)
		}
		// A slide of another size than the first is shown at the first's: its boxes are scaled to it.
		k := float64(deck.W) / float64(sl.W)
		ps := pptxSlide{Title: sl.Title, Notes: sl.Notes}

		// 1. Read slide transition.
		if trVal, err := tab.eval(deckSlideTransition); err == nil {
			if tr, ok := trVal.(string); ok {
				ps.Transition = validSlideTransition(tr)
			}
		}

		// 2. Collect @font-face declarations for font embedding.
		if fv, err := tab.eval(deckMeasureFonts); err == nil {
			var faces []deckFontFaceDOM
			if fRaw, _ := fv.(string); json.Unmarshal([]byte(fRaw), &faces) == nil {
				allFontFaces = append(allFontFaces, faces...)
			}
		}

		// 3. Capture complex looping CSS-animated mockups (e.g. interactive phone demos) as MP4 clips
		//    BEFORE hiding text, then restore reduced-motion for the crisp static background pass.
		animClips := captureDeckAnimClips(ctx, tab, sl, k)
		if len(animClips) > 0 {
			ps.Videos = append(ps.Videos, animClips...)
			// Restore reduced-motion so the static background pass is clean.
			_, _ = tab.call("Emulation.setEmulatedMedia", map[string]any{"features": []map[string]any{{"name": "prefers-reduced-motion", "value": "reduce"}}})
		}

		// 4. Extract <video> elements.
		if vv, vErr := tab.eval(deckMeasureVideos); vErr == nil {
			var vids []deckVideoDOM
			if vRaw, _ := vv.(string); json.Unmarshal([]byte(vRaw), &vids) == nil && len(vids) > 0 {
				for _, vd := range vids {
					pv, reason := resolveDeckVideo(ctx, run.L, run.Artifact, sl.Path, vd, k)
					if reason != "" {
						warn := fmt.Sprintf("[PPTX export: video %q could not be embedded (%s); kept as static frame]", vd.Src, reason)
						if run.L.cfg.Log != nil {
							run.L.cfg.Log("warn", "deck pptx video skipped", fmt.Errorf("%s: %s", sl.Title, warn))
						}
						if strings.TrimSpace(ps.Notes) != "" {
							ps.Notes += "\n" + warn
						} else {
							ps.Notes = warn
						}
						continue
					}
					ps.Videos = append(ps.Videos, pv)
				}
			}
		}

		// 5. Extract animated GIF / animated WebP images and hide them before the background screenshot.
		if iv, iErr := tab.eval(deckMeasureAnimImages); iErr == nil {
			var imgs []deckAnimImageDOM
			if iRaw, _ := iv.(string); json.Unmarshal([]byte(iRaw), &imgs) == nil && len(imgs) > 0 {
				var hideIdx []int
				for idx, im := range imgs {
					if pi, ok := resolveDeckAnimImage(ctx, run.L, run.Artifact, sl.Path, im, k); ok {
						ps.Images = append(ps.Images, pi)
						hideIdx = append(hideIdx, idx)
					}
				}
				if len(hideIdx) > 0 {
					idsJSON, _ := json.Marshal(hideIdx)
					_, _ = tab.eval(fmt.Sprintf(`(() => { for (const i of %s) { const el = document.querySelector('[data-tk-anim-idx="'+i+'"]'); if (el) el.style.setProperty('visibility','hidden','important'); } return true; })()`, string(idsJSON)))
				}
			}
		}

		// 6. Measure editable text blocks (and hide only their glyphs for the background screenshot).
		v, err := tab.eval(deckMeasure)
		if err != nil {
			return fmt.Errorf("%s: %w", sl.Title, err)
		}
		raw, _ := v.(string)
		var blocks []deckBlock
		if err := json.Unmarshal([]byte(raw), &blocks); err != nil {
			return fmt.Errorf("%s: %w", sl.Title, err)
		}

		// 7. Capture the background picture.
		pic, err := tab.png()
		if err != nil {
			return fmt.Errorf("%s: %w", sl.Title, err)
		}
		ps.Picture = pic

		for _, b := range blocks {
			// Skip text that sits inside a captured looping CSS-animation video clip so it doesn't duplicate over the video.
			if len(animClips) > 0 && pointInAnyVideo(b.X+b.W/2, b.Y+b.H/2, animClips, k) {
				continue
			}
			t := b.text()
			if k != 1 {
				t.X, t.Y, t.W, t.H, t.LineH = t.X*k, t.Y*k, t.W*k, t.H*k, t.LineH*k
				for j := range t.Runs {
					t.Runs[j].Size *= k
					t.Runs[j].Spacing *= k
				}
			}
			for _, r := range t.Runs {
				if r.Font != "" {
					usedFonts[r.Font] = true
				}
			}
			ps.Texts = append(ps.Texts, t)
		}
		deck.Slides = append(deck.Slides, ps)
		run.Progress(0.85 * float64(i+1) / float64(len(slides)))
	}

	// Embed all local/kit web fonts used across the slides.
	deck.Fonts = buildPPTXFonts(run.L, run.Artifact, allFontFaces, usedFonts)
	run.Progress(0.95)

	var buf bytes.Buffer
	if err := writePPTX(&buf, deck); err != nil {
		return err
	}
	return os.WriteFile(run.Out, buf.Bytes(), 0o666)
}
