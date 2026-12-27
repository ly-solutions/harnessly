package design

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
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
// animation attributes, and hides ONLY the words it wrote down (a highlight without colour) so that borders, markers
// and currentColor SVGs remain intact in the background picture. Text that is cut, covered, turned or painted in a way
// a text box cannot hold stays in the picture.
var deckMeasure = strings.Replace(deckMeasureJS, "MAXBOXES", strconv.Itoa(pptxMaxBoxes), 1)

const deckMeasureJS = `(() => {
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
  const decorations = new Set();
  const linked = new Set();
  const cs = (el) => getComputedStyle(el);
  const rotated = (el) => {
    for (let n = el; n && n.nodeType === 1; n = n.parentElement) {
      const s = cs(n), t = s.transform;
      if ((s.rotate && s.rotate !== 'none' && parseFloat(s.rotate) !== 0) || (s.scale && s.scale !== 'none' && s.scale.split(' ').some((v) => Number(v) !== 1))) return true;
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
  // Whatever changes the look of the words as a whole cannot be said in a text box.
  const effects = (el) => {
    for (let n = el; n && n.nodeType === 1; n = n.parentElement) {
      const s = cs(n);
      if (s.webkitLineClamp && s.webkitLineClamp !== 'none') return true;
      if (s.textOverflow === 'ellipsis' && s.overflow !== 'visible' && n.scrollWidth > n.clientWidth) return true;
      if (s.filter !== 'none' && !/^blur\(0(px)?\)$/.test(s.filter)) return true;
      if (s.mixBlendMode !== 'normal') return true;
      const mask = s.maskImage || s.webkitMaskImage;
      if (mask && mask !== 'none') return true;
    }
    return false;
  };
  // paints is whether an element hides what is under it: a picture, a fill, a blur, not an empty wrapper over the slide.
  const paints = (n) => {
    const s = cs(n);
    if (s.visibility === 'hidden') return false;
    const o = opacity(n);
    if (o < 0.3) return false;
    if (/^(IMG|VIDEO|CANVAS|IFRAME)$/.test(n.tagName) || (n instanceof SVGElement && n.tagName.toLowerCase() !== 'svg')) return true;
    if (rgba(s.backgroundColor).a * o >= 0.5) return true;
    if (s.backdropFilter && s.backdropFilter !== 'none') return true;
    const b = n.getBoundingClientRect();
    return s.backgroundImage !== 'none' && b.width * b.height < W * H * 0.6;
  };
  // shown is whether a piece of a line is seen whole: not cut by a container or the slide, not under something else.
  const shown = (p, owner) => {
    const y = (p.top + p.bottom) / 2, h = p.bottom - p.top, mid = (p.left + p.right) / 2;
    const inset = Math.min(2, (p.right - p.left) / 4);
    for (const [px, py] of [[p.left + inset, y], [mid, y], [p.right - inset, y], [mid, p.top + h * 0.25], [mid, p.bottom - h * 0.25]]) {
      let found = false;
      for (const n of document.elementsFromPoint(px, py)) {
        if (n === p.el || n === owner || p.el.contains(n) || owner.contains(n)) { found = true; break; }
        if (!n.contains(owner) && paints(n)) return false;
      }
      if (!found) return false;
    }
    return true;
  };
  const pagesOf = /^(sinopia:page\/|(?![a-z][a-z0-9+.-]*:|\/\/|#)[^?#]*\.dc\.html)/i;
  const isInline = (el) => {
    if (SKIP.has(el.tagName) || el.tagName === 'BR') return false;
    const d = cs(el).display;
    if (d !== 'inline') return false;
    for (const c of el.children) if (c.tagName !== 'BR' && !isInline(c)) return false;
    return true;
  };
  const preserves = (s) => ['pre', 'pre-wrap', 'break-spaces'].includes(s.whiteSpace);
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
  // actorOf is the number of the thing that moves (deckMark) the element is in, -1 when it stands still.
  const actorOf = (el) => { const by = el.closest('[data-tk-actor]'); return by ? Number(by.getAttribute('data-tk-actor')) : -1; };
  // Words that come at another moment are a box of their own.
  const apart = (el) => el.closest('[data-tk-actor],[data-step]');
  const said = [];
  const hrefOf = (el) => {
    for (let n = el; n && n.nodeType === 1; n = n.parentElement) {
      if (n.tagName === 'A' && n.hasAttribute('href')) {
        const h = (n.getAttribute('href') || '').trim();
        if (/^(https?:|mailto:)/i.test(h) || pagesOf.test(h)) return h;
      }
    }
    return '';
  };
  const shadowOf = (s) => {
    const m = /^(rgba?\([^)]*\)|color\([^)]*\)|#[0-9a-f]+|[a-z]+) (-?[\d.]+)px (-?[\d.]+)px ([\d.]+)px/i.exec(s.textShadow);
    if (!m) return null;
    const c = rgba(m[1]);
    return c.a > 0 ? { c: c.c, a: c.a, x: Number(m[2]), y: Number(m[3]), blur: Number(m[4]) } : null;
  };
  // decorated finds the lines drawn under and through the words: a line comes from any element the words are in.
  const decorated = (el, owner) => {
    const out = { u: false, s: false, from: [] };
    for (let n = el; n && n.nodeType === 1; n = n.parentElement) {
      const line = cs(n).textDecorationLine;
      if (line !== 'none') {
        out.u = out.u || line.includes('underline');
        out.s = out.s || line.includes('line-through');
        out.from.push(n);
      }
      if (cs(n).display !== 'inline') break;
    }
    return out;
  };
  const graphemes = (text) => (window.Intl && Intl.Segmenter ? [...new Intl.Segmenter().segment(text)].map((g) => g.segment) : Array.from(text));
  // make writes down a block as the lines the browser broke it into, so that another program breaks it at the same
  // places. A line in one piece at a place of its own (beside a picture, after a padding) becomes a box of its own.
  const make = (nodes, owner) => {
    const os = cs(owner);
    if (hidden(owner) || rotated(owner) || effects(owner)) return;
    if (os.writingMode !== 'horizontal-tb' || os.direction === 'rtl') return;
    const op = opacity(owner);
    if (op < 0.05) return;
    const looks = new Map();
    const lined = new Set();
    let leave = false;
    const lookOf = (el) => {
      if (looks.has(el)) return looks.get(el);
      const s = cs(el);
      const col = rgba(s.webkitTextFillColor && s.webkitTextFillColor !== s.color ? s.webkitTextFillColor : s.color);
      if (s.backgroundClip === 'text' || s.webkitBackgroundClip === 'text' || col.a === 0 || parseFloat(s.webkitTextStrokeWidth) > 0) leave = true;
      if (s.visibility === 'hidden' || opacity(el) < op - 1e-3 || (el !== owner && s.filter !== 'none')) leave = true;
      const ls = parseFloat(s.letterSpacing);
      const deco = decorated(el, owner);
      deco.from.forEach((n) => lined.add(n));
      const look = {
        sz: parseFloat(s.fontSize), w: parseInt(s.fontWeight, 10) || 400, b: parseInt(s.fontWeight, 10) >= 600 || s.fontWeight === 'bold', i: /italic|oblique/.test(s.fontStyle),
        u: deco.u, s: deco.s, c: col.c, a: Math.round(col.a * op * 1000) / 1000, f: family(s), spc: Number.isFinite(ls) ? ls : 0,
        href: hrefOf(el), sh: shadowOf(s),
      };
      looks.set(el, look);
      return look;
    };
    const pieces = [];
    let cur = null, line = 0, hardBreaks = 0;
    const put = (text, el, box, afterSoftHyphen = false) => {
      const space = /^[ \t\r\f\n]*$/.test(text), by = apart(el);
      if (space && hardBreaks) return;
      if (cur) {
        const h = Math.min(box.height, cur.last.height);
        const down = (box.top + box.bottom) / 2 - (cur.last.top + cur.last.bottom) / 2;
        const next = hardBreaks > 0 || (box.left < cur.right - 1 && down > h / 3) || box.top >= cur.last.bottom - 1;
        if (next) {
          if (afterSoftHyphen) cur.runs[cur.runs.length - 1].t += '-';
          line++;
        }
        if (next || box.left - cur.right > Math.max(2, h * 0.06) || (!space && cur.by !== by)) cur = null;
      }
      if (!cur) {
        if (space) return;
        const breaks = pieces.length && pieces[pieces.length - 1].line < line ? Math.max(1, hardBreaks) : 0;
        hardBreaks = 0;
        cur = { line, breaks, by, actor: actorOf(el), left: box.left, right: box.right, end: box.right, top: box.top, bottom: box.bottom, el, runs: [], sizes: new Set() };
        pieces.push(cur);
      }
      cur.last = box;
      cur.right = Math.max(cur.right, box.right);
      const look = lookOf(el);
      if (!space) {
        cur.end = cur.right;
        cur.top = Math.min(cur.top, box.top);
        cur.bottom = Math.max(cur.bottom, box.bottom);
        cur.sizes.add(look.sz + '/' + look.f);
      }
      const prev = cur.runs[cur.runs.length - 1];
      if (prev && prev.el === el) prev.t += text; else cur.runs.push({ el, t: text });
    };
    const range = document.createRange();
    const boxOf = (node, from, to) => {
      range.setStart(node, from);
      range.setEnd(node, to);
      return [...range.getClientRects()].filter((r) => r.width > 0.01 && r.height > 0.5);
    };
    const texts = [];
    const walk = (node, el) => {
      if (node.nodeType === 1) {
        if (node.tagName === 'BR' && cur && node.getClientRects().length) hardBreaks++;
        for (const c of node.childNodes) walk(c, node);
        return;
      }
      if (node.nodeType !== 3 || !node.data) return;
      const s = cs(el);
      const pre = preserves(s);
      let at = 0, any = false;
      // Split only at collapsible spaces. Keep both no-break spaces (U+00A0 and U+202F) with their words.
      for (const word of node.data.split(/(\n|[ \t\r\f]+)/)) {
        const from = at;
        at += word.length;
        if (!word) continue;
        if (word === '\n' && (pre || s.whiteSpace === 'pre-line')) {
          if (cur) hardBreaks++;
          continue;
        }
        const boxes = boxOf(node, from, at);
        if (!boxes.length) continue;
        any = true;
        if (/^[ \t\r\f\n]+$/.test(word)) { put(pre ? word.replace(/\t/g, '    ') : ' ', el, boxes[0]); continue; }
        const said = transform(word, s);
        if (boxes.length === 1) { put(said.replace(/\u00ad/g, ''), el, boxes[0]); continue; }
        // The word itself was broken: letter by letter.
        const letters = graphemes(word), shownAs = graphemes(said);
        let k = from;
        letters.forEach((g, i) => {
          const b = boxOf(node, k, k + g.length);
          k += g.length;
          if (!b.length || g === '\u00ad') return;
          // Chromium includes the preceding discretionary hyphen as
          // an extra rect for the first letter of the following line.
          const after = letters[i - 1] === '\u00ad';
          put(shownAs.length === letters.length ? shownAs[i] : g, el, after ? b[b.length - 1] : b[0], after);
        });
      }
      if (any) texts.push(node);
    };
    for (const n of nodes) walk(n, owner);
    if (leave || !pieces.length) return;
    for (const p of pieces) {
      const last = p.runs[p.runs.length - 1];
      last.t = last.t.replace(/[ \t]+$/, '');
      p.runs = p.runs.filter((r) => r.t).map((r) => ({ t: r.t, n: said.push(r.el) - 1, ...lookOf(r.el) }));
    }
    if (!pieces.every((p) => shown(p, owner))) return;
    const align = { left: 'l', start: 'l', center: 'ctr', right: 'r', end: 'r' }[os.textAlign] || 'l';
    const same = (list, by) => Math.max(...list) - Math.min(...list) <= by;
    // Measure the line height across an empty line, too. Treating a double break as one line
    // doubles its pitch and moves the whole text box up.
    const pitches = pieces.slice(1).map((p, i) => (p.top - pieces[i].top) / (p.breaks || 1));
    const plain = pieces.length > 1 && pieces.every((p) => p.by === pieces[0].by) && pieces.length === pieces[pieces.length - 1].line + 1 &&
      pieces.every((p) => p.sizes.size === 1 && [...p.sizes][0] === [...pieces[0].sizes][0]) && same(pitches, 2) &&
      (align === 'ctr' ? same(pieces.map((p) => p.left + p.end), 6) : align === 'r' ? same(pieces.map((p) => p.end), 3) : same(pieces.slice(1).map((p) => p.left), 2));
    const boxes = [];
    if (plain) {
      const left = Math.min(...pieces.map((p) => p.left)), right = Math.max(...pieces.map((p) => p.end));
      const gaps = pieces.reduce((n, p) => n + p.breaks, 0);
      const first = pieces[0], pitch = (pieces[pieces.length - 1].top - first.top) / gaps;
      boxes.push({
        x: left, y: first.top - (pitch - (first.bottom - first.top)) / 2, w: right - left, h: pitch * (gaps + 1),
        align, lh: pitch, indent: align === 'l' ? first.left - left : 0, actor: first.actor,
        runs: pieces.flatMap((p) => [...Array.from({ length: p.breaks }, () => ({ br: true })), ...p.runs]),
      });
    } else {
      for (const p of pieces) {
        const alone = pieces.filter((q) => q.line === p.line).length === 1;
        boxes.push({ x: p.left, y: p.top, w: p.end - p.left, h: p.bottom - p.top, align: alone ? align : 'l', lh: p.bottom - p.top, actor: p.actor, runs: p.runs });
      }
    }
    if (blocks.length + boxes.length > MAXBOXES) return;
    blocks.push(...boxes);
    mine.push(...texts);
    lined.forEach((n) => decorations.add(n));
    looks.forEach((_, el) => { const a = el.closest('a[href]'); if (a) linked.add(a); });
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
  // What is over what is asked of the browser, which does not count an element the pointer passes through.
  const reach = document.createElement('style');
  reach.textContent = '*{pointer-events:auto !important}';
  document.head.append(reach);
  group(document.body);
  reach.remove();
  // The words change as the slide goes on: their looks are asked for again at every step.
  window.__tkWords = () => said.map((el) => {
    const s = cs(el), c = rgba(s.webkitTextFillColor && s.webkitTextFillColor !== s.color ? s.webkitTextFillColor : s.color);
    return { c: c.c, a: hidden(el) ? 0 : Math.round(c.a * opacity(el) * 1000) / 1000 };
  });
  // Only the words written down are taken out of the picture: the markers of a list, what a style adds before and after
  // and the words left where they are stay in it.
  const gone = document.createElement('style');
  gone.textContent = '::highlight(tk-gone){color:transparent;-webkit-text-fill-color:transparent;text-shadow:none;text-decoration:none}';
  document.head.append(gone);
  CSS.highlights.set('tk-gone', new Highlight(...mine.map((n) => { const r = document.createRange(); r.selectNodeContents(n); return r; })));
  decorations.forEach((n) => n.style.setProperty('text-decoration-color', 'transparent', 'important'));
  // A link that is not words (a card, a picture) is a place to press.
  const links = [];
  for (const el of document.querySelectorAll('a[href]')) {
    const href = hrefOf(el), r = el.getBoundingClientRect();
    if (!href || linked.has(el) || hidden(el) || r.width < 2 || r.height < 2) continue;
    links.push({ x: r.left, y: r.top, w: r.width, h: r.height, href, step: ` + deckMediaStep + `(el), actor: actorOf(el) });
  }
  return JSON.stringify({ blocks, links: links.slice(0, 100) });
})()`

// deckMeasureFonts collects all @font-face rules from the slide's stylesheets with resolved URLs. A sheet of the open
// font library (open are its addresses) is not readable where it is linked, so it is read once more; of its many parts
// only those with letters of the slide count.
const deckMeasureFonts = `(async (open) => {
  const out = [];
  const URL_RE = /url\(\s*(?:"([^"]*)"|'([^']*)'|([^)"'\s]+))\s*\)/g;
  const isOpen = (url) => open.some((o) => String(url).startsWith(o));
  const letters = [...new Set(document.body.textContent)].map((c) => c.codePointAt(0)).filter((c) => c > 32);
  const wanted = (range) => !range || range.split(',').some((part) => {
    const m = /^U\+([0-9A-F?]+)(?:-([0-9A-F]+))?$/i.exec(part.trim());
    if (!m) return true;
    const lo = parseInt(m[1].replace(/\?/g, '0'), 16), hi = parseInt(m[2] || m[1].replace(/\?/g, 'F'), 16);
    return letters.some((c) => c >= lo && c <= hi);
  });
  const walk = async (sheet, seen, href) => {
    if (!sheet || seen.has(sheet)) return;
    seen.add(sheet);
    let rules;
    try { rules = sheet.cssRules; } catch (_) {
      if (!isOpen(sheet.href)) return;
      try {
        const got = await fetch(sheet.href, { signal: AbortSignal.timeout(10000) }), read = new CSSStyleSheet();
        if (!got.ok) return;
        read.replaceSync(await got.text());
        await walk(read, seen, sheet.href);
      } catch (_) {}
      return;
    }
    const base = href || sheet.href || document.baseURI;
    for (const r of rules) {
      if (r instanceof CSSImportRule) { await walk(r.styleSheet, seen); continue; }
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
            if (!isOpen(abs) || wanted(r.style.getPropertyValue('unicode-range'))) out.push({ family: fam, weight, style, src: abs });
          } catch (_) {}
        }
      }
    }
  };
  const seen = new Set();
  for (const s of document.styleSheets) if (!s.disabled) await walk(s, seen);
  for (const s of document.adoptedStyleSheets || []) await walk(s, seen);
  return JSON.stringify(out);
})(%s)`

// deckMeasureVideos waits briefly for videos to decode their first frame, collects their geometry and playback
// flags, and returns JSON.
const deckMeasureVideos = `(async () => {
  // seenBox is the part of a video or a picture that is seen, how much of it is cut on each side, and its corners.
  const seenBox = (el, nw, nh) => {
    const s = getComputedStyle(el);
    const r = el.getBoundingClientRect();
    let c = { l: r.left, t: r.top, r: r.right, b: r.bottom };
    if (nw > 0 && nh > 0 && /^(cover|contain|scale-down|none)$/.test(s.objectFit)) {
      const fit = Math.min(r.width / nw, r.height / nh);
      const k = s.objectFit === 'cover' ? Math.max(r.width / nw, r.height / nh) : s.objectFit === 'none' ? 1 : s.objectFit === 'scale-down' ? Math.min(1, fit) : fit;
      const at = s.objectPosition.split(' ');
      const place = (v, room) => (/%$/.test(v) ? (parseFloat(v) / 100) * room : parseFloat(v) || 0);
      const x = r.left + place(at[0], r.width - nw * k), y = r.top + place(at[1] || '50%', r.height - nh * k);
      c = { l: x, t: y, r: x + nw * k, b: y + nh * k };
    }
    let v = { l: Math.max(c.l, r.left, 0), t: Math.max(c.t, r.top, 0), r: Math.min(c.r, r.right, innerWidth), b: Math.min(c.b, r.bottom, innerHeight) };
    let radius = parseFloat(s.borderTopLeftRadius) || 0;
    if (/%$/.test(s.borderTopLeftRadius)) radius = (radius / 100) * Math.min(r.width, r.height);
    for (let n = el.parentElement; n && n !== document.body; n = n.parentElement) {
      const o = getComputedStyle(n);
      if (o.overflowX === 'visible' && o.overflowY === 'visible') continue;
      const b = n.getBoundingClientRect();
      v = { l: Math.max(v.l, b.left), t: Math.max(v.t, b.top), r: Math.min(v.r, b.right), b: Math.min(v.b, b.bottom) };
      if (Math.abs(v.l - b.left) < 3 && Math.abs(v.t - b.top) < 3 && Math.abs(v.r - b.right) < 3 && Math.abs(v.b - b.bottom) < 3) radius = Math.max(radius, parseFloat(o.borderTopLeftRadius) || 0);
    }
    const w = c.r - c.l, h = c.b - c.t;
    if (v.r - v.l < 2 || v.b - v.t < 2 || w <= 0 || h <= 0) return null;
    return { x: v.l, y: v.t, w: v.r - v.l, h: v.b - v.t, radius, crop: [(v.l - c.l) / w, (v.t - c.t) / h, (c.r - v.r) / w, (c.b - v.b) / h] };
  };
  const vids = [...document.querySelectorAll('video')];
  await ` + deckFirstFrames + `(vids);
  const out = [];
  for (const [index, el] of vids.entries()) {
    const cs = getComputedStyle(el);
    if (cs.display === 'none' || cs.visibility === 'hidden' || parseFloat(cs.opacity) === 0) continue;
    const seen = seenBox(el, el.videoWidth, el.videoHeight);
    if (!seen) continue;
    // A media query or an unsupported codec may have ruled out the first source.
    const src = el.currentSrc || el.getAttribute('src') || el.querySelector('source[src]')?.getAttribute('src') || '';
    let posterData = '';
    try {
      if (el.videoWidth > 0 && el.videoHeight > 0) {
        const c = document.createElement('canvas');
        // Bound each fallback PNG in the JSON reply. Keep the uncropped aspect ratio.
        const scale = Math.min(1, 1920 / Math.max(el.videoWidth, el.videoHeight));
        c.width = Math.max(1, Math.round(el.videoWidth * scale));
        c.height = Math.max(1, Math.round(el.videoHeight * scale));
        c.getContext('2d').drawImage(el, 0, 0, c.width, c.height);
        posterData = c.toDataURL('image/png');
      }
    } catch (_) {}
    const step = ` + deckMediaStep + `(el);
    out.push({
      ...seen, index, vw: el.videoWidth, vh: el.videoHeight,
      src, poster: el.getAttribute('poster') || '', posterData,
      autoplay: el.hasAttribute('autoplay'),
      loop: el.hasAttribute('loop'),
      muted: el.hasAttribute('muted') || el.muted,
      controls: el.hasAttribute('controls'),
      step, actor: el.closest('[data-tk-actor]') ? Number(el.closest('[data-tk-actor]').getAttribute('data-tk-actor')) : -1,
    });
  }
  return JSON.stringify(out);
})()`

// deckMeasureAnimImages collects visible <img> elements whose URL ends with .gif or .webp so animated ones
// can be extracted as live GIF overlays instead of being flattened into the slide's PNG.
const deckMeasureAnimImages = `(() => {
  // seenBox is the part of a video or a picture that is seen, how much of it is cut on each side, and its corners.
  const seenBox = (el, nw, nh) => {
    const s = getComputedStyle(el);
    const r = el.getBoundingClientRect();
    let c = { l: r.left, t: r.top, r: r.right, b: r.bottom };
    if (nw > 0 && nh > 0 && /^(cover|contain|scale-down|none)$/.test(s.objectFit)) {
      const fit = Math.min(r.width / nw, r.height / nh);
      const k = s.objectFit === 'cover' ? Math.max(r.width / nw, r.height / nh) : s.objectFit === 'none' ? 1 : s.objectFit === 'scale-down' ? Math.min(1, fit) : fit;
      const at = s.objectPosition.split(' ');
      const place = (v, room) => (/%$/.test(v) ? (parseFloat(v) / 100) * room : parseFloat(v) || 0);
      const x = r.left + place(at[0], r.width - nw * k), y = r.top + place(at[1] || '50%', r.height - nh * k);
      c = { l: x, t: y, r: x + nw * k, b: y + nh * k };
    }
    let v = { l: Math.max(c.l, r.left, 0), t: Math.max(c.t, r.top, 0), r: Math.min(c.r, r.right, innerWidth), b: Math.min(c.b, r.bottom, innerHeight) };
    let radius = parseFloat(s.borderTopLeftRadius) || 0;
    if (/%$/.test(s.borderTopLeftRadius)) radius = (radius / 100) * Math.min(r.width, r.height);
    for (let n = el.parentElement; n && n !== document.body; n = n.parentElement) {
      const o = getComputedStyle(n);
      if (o.overflowX === 'visible' && o.overflowY === 'visible') continue;
      const b = n.getBoundingClientRect();
      v = { l: Math.max(v.l, b.left), t: Math.max(v.t, b.top), r: Math.min(v.r, b.right), b: Math.min(v.b, b.bottom) };
      if (Math.abs(v.l - b.left) < 3 && Math.abs(v.t - b.top) < 3 && Math.abs(v.r - b.right) < 3 && Math.abs(v.b - b.bottom) < 3) radius = Math.max(radius, parseFloat(o.borderTopLeftRadius) || 0);
    }
    const w = c.r - c.l, h = c.b - c.t;
    if (v.r - v.l < 2 || v.b - v.t < 2 || w <= 0 || h <= 0) return null;
    return { x: v.l, y: v.t, w: v.r - v.l, h: v.b - v.t, radius, crop: [(v.l - c.l) / w, (v.t - c.t) / h, (c.r - v.r) / w, (c.b - v.b) / h] };
  };
  const out = [];
  let idx = 0;
  for (const el of document.querySelectorAll('img[src]')) {
    const cs = getComputedStyle(el);
    if (cs.display === 'none' || cs.visibility === 'hidden' || parseFloat(cs.opacity) === 0) continue;
    const src = el.currentSrc || el.getAttribute('src') || '';
    if (!/\.(gif|webp)(?:[?#]|$)/i.test(src)) continue;
    const seen = seenBox(el, el.naturalWidth, el.naturalHeight);
    if (!seen) continue;
    const step = ` + deckMediaStep + `(el);
    el.setAttribute('data-tk-anim-idx', String(idx));
    out.push({ ...seen, src, alt: el.getAttribute('alt') || '', step, actor: el.closest('[data-tk-actor]') ? Number(el.closest('[data-tk-actor]').getAttribute('data-tk-actor')) : -1 });
    idx++;
  }
  return JSON.stringify(out);
})()`

// deckSlideTransition reads optional data-transition from the slide's DOM.
const deckSlideTransition = `(() => {
  const el = document.querySelector('#dc-root [data-transition]') || document.querySelector('[data-transition]');
  return el ? (el.getAttribute('data-transition') || '').trim().toLowerCase() : '';
})()`

// deckVideosAway takes the videos of a list (their places among the page's) out of the slide's picture: they are in the
// file themselves, and one that comes in later must not be seen before.
const deckVideosAway = `((list) => { const all = document.querySelectorAll('video'); list.forEach((i) => all[i] && all[i].style.setProperty('opacity', '0', 'important')); return true; })(%s)`

// texts are the boxes of a block: one, that changes its colour on a click when the whole of it does, or one after
// another where the click changes a part of it or how much it is seen through.
func (b deckBlock) texts(words [][]deckWord, m deckMotion, come func(actor, step int, box [4]float64) (int, *pptxEffect)) []pptxText {
	at := func(n, i int) deckWord {
		if n < len(words) && i < len(words[n]) {
			return words[n][i]
		}
		return deckWord{}
	}
	same := func(x, y deckWord) bool { return x.C == y.C && math.Abs(x.A-y.A) < 0.02 }
	first := 0
	if len(words) > 0 {
		for first < len(words)-1 && !slices.ContainsFunc(b.Runs, func(r deckRun) bool { return !r.Br && at(first, r.N).A > 0.05 }) {
			first++
		}
	}
	dress := func(t pptxText, n int) pptxText {
		t.Runs = slices.Clone(t.Runs)
		for i, r := range b.Runs {
			if w := at(n, r.N); !r.Br && w.C != "" {
				t.Runs[i].Color, t.Runs[i].Alpha = w.C, w.A
			}
		}
		return t
	}
	one := dress(b.text(), first)
	one.Step, one.Enter = come(b.Actor, first, [4]float64{b.X, b.Y, b.W, b.H})
	out := []pptxText{one}
	for n := first + 1; n < len(words); n++ {
		changes, whole := false, true
		var to deckWord
		seen := false
		for _, r := range b.Runs {
			if r.Br {
				continue
			}
			was, now := at(n-1, r.N), at(n, r.N)
			changes = changes || !same(was, now)
			whole = whole && math.Abs(was.A-now.A) < 0.02 && (!seen || same(to, now))
			to, seen = now, true
		}
		if !changes {
			continue
		}
		last := &out[len(out)-1]
		if whole {
			last.Recolor = append(last.Recolor, pptxRecolor{Step: n, DurMs: m.turn(n), Color: to.C})
			continue
		}
		next := dress(b.text(), n)
		next.Step, next.Enter = n, &pptxEffect{DurMs: m.turn(n), FadeMs: m.turn(n)}
		last.Leave = &pptxLeave{Step: n, DelayMs: m.turn(n)}
		out = append(out, next)
	}
	return out
}

// deckBlock is a block of text as deckMeasure writes it.
type deckBlock struct {
	X      float64   `json:"x"`
	Y      float64   `json:"y"`
	W      float64   `json:"w"`
	H      float64   `json:"h"`
	Align  string    `json:"align"`
	LH     float64   `json:"lh"`
	Indent float64   `json:"indent"`
	Actor  int       `json:"actor"`
	Runs   []deckRun `json:"runs"`
}

type deckRun struct {
	T    string  `json:"t"`
	N    int     `json:"n"`
	Br   bool    `json:"br"`
	Sz   float64 `json:"sz"`
	B    bool    `json:"b"`
	W    int     `json:"w"`
	I    bool    `json:"i"`
	U    bool    `json:"u"`
	S    bool    `json:"s"`
	C    string  `json:"c"`
	A    float64 `json:"a"`
	F    *string `json:"f"`
	Sp   float64 `json:"spc"`
	Href string  `json:"href"`
	Sh   *struct {
		C    string  `json:"c"`
		A    float64 `json:"a"`
		X    float64 `json:"x"`
		Y    float64 `json:"y"`
		Blur float64 `json:"blur"`
	} `json:"sh"`
}

func (b deckBlock) text() pptxText {
	t := pptxText{
		X: b.X, Y: b.Y, W: b.W, H: b.H,
		Align: b.Align, LineH: b.LH, Indent: b.Indent,
	}
	for _, r := range b.Runs {
		run := pptxRun{
			Text: r.T, Br: r.Br, Size: r.Sz,
			Bold: r.B, Weight: r.W, Italic: r.I, Underline: r.U, Strike: r.S,
			Color: r.C, Alpha: r.A, Spacing: r.Sp, Href: r.Href,
		}
		if r.F != nil {
			run.Font = *r.F
		}
		if r.Sh != nil {
			run.Shadow = &pptxShadow{Color: r.Sh.C, Alpha: r.Sh.A * r.A, X: r.Sh.X, Y: r.Sh.Y, Blur: r.Sh.Blur}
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
	slides, err := run.L.runSlides(run)
	if err != nil {
		return err
	}
	sh, done, err := run.L.exportShooter(ctx, run.Artifact)
	if err != nil {
		return err
	}
	defer done()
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

	if err := tab.player(ctx, slides[0]); err != nil {
		return err
	}
	var allFontFaces []deckFontFaceDOM
	usedFonts := pptxFontUse{}
	var losses pptxLosses

	for i, sl := range slides {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := run.show(ctx, tab, &sl, deckScale(sl.W)); err != nil {
			return err
		}
		// A slide of another size than the first is shown whole in the first's: its boxes are scaled and moved to it.
		k := min(float64(deck.W)/float64(sl.W), float64(deck.H)/float64(sl.H))
		dx, dy := (float64(deck.W)-float64(sl.W)*k)/2, (float64(deck.H)-float64(sl.H)*k)/2
		banded := dx > 1 || dy > 1
		ps := pptxSlide{Title: sl.Title, Notes: sl.Notes}

		// 1. Read slide transition.
		if trVal, err := tab.eval(deckSlideTransition); err == nil {
			if tr, ok := trVal.(string); ok {
				if ps.Transition = validSlideTransition(tr); ps.Transition == "" {
					ps.Transition = "quick"
				}
			}
		}

		// 2. Collect @font-face declarations for font embedding.
		if fv, err := tab.eval(fmt.Sprintf(deckMeasureFonts, jsJSON(deckOpenFonts))); err == nil {
			var faces []deckFontFaceDOM
			if fRaw, _ := fv.(string); json.Unmarshal([]byte(fRaw), &faces) == nil {
				allFontFaces = append(allFontFaces, faces...)
			}
		}

		// 3. Read how the board moves, and record what goes on without an end. That sets the slide going from its
		//    beginning: it is opened again, at rest, with everything its clicks bring.
		motion, err := tab.readMotion(ctx, sl, k)
		if err != nil && ctx.Err() == nil {
			// A board that was opened anew under the exporter's hands is played once more.
			if err := run.show(ctx, tab, &sl, deckScale(sl.W)); err != nil {
				return err
			}
			motion, err = tab.readMotion(ctx, sl, k)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", sl.Title, err)
		}
		if motion.left {
			losses.videos = append(losses.videos, sl.Title)
		}
		if len(motion.tracks) > deckTracksMax {
			motion.tracks = motion.tracks[:deckTracksMax]
			losses.steps = append(losses.steps, "«"+sl.Title+"»")
		}
		if err := run.show(ctx, tab, &sl, deckScale(sl.W)); err != nil {
			return err
		}
		steps, err := tab.step(math.MaxInt32, true)
		if err != nil {
			return fmt.Errorf("%s: %w", sl.Title, err)
		}
		if len(steps) > pptxStagesMax {
			losses.steps = append(losses.steps, "«"+sl.Title+"»")
		}
		paths := make([][]int, 0, len(motion.tracks))
		for _, tr := range motion.tracks {
			paths = append(paths, tr.Path)
		}
		there, inside := []bool{}, []int{}
		if err := tab.evalJSON(fmt.Sprintf(deckMark, jsJSON(paths)), &there); err != nil {
			return fmt.Errorf("%s: %w", sl.Title, err)
		}
		if err := tab.evalJSON(fmt.Sprintf(deckActorAt, jsJSON(append([][]int{}, motion.paths...))), &inside); err != nil {
			return fmt.Errorf("%s: %w", sl.Title, err)
		}
		// come is when a shape comes in and how: with the thing it is in, or on the click it is first seen at.
		boardW, boardH := float64(deck.W)/k, float64(deck.H)/k
		come := func(actor, step int, box [4]float64) (int, *pptxEffect) {
			if actor >= 0 && actor < len(motion.tracks) && motion.tracks[actor].Moment >= step {
				return motion.tracks[actor].Moment, motion.tracks[actor].effect(box, boardW, boardH)
			}
			return step, nil
		}
		// ofStep is the click that a data-step of the board is.
		ofStep := func(v int) int { return min(slices.Index(steps, v)+1, pptxStagesMax) }
		animClips := motion.clips
		for i, c := range animClips {
			if i < len(inside) {
				animClips[i].Step, animClips[i].Enter = come(inside[i], c.Step, [4]float64{c.X / k, c.Y / k, c.W / k, c.H / k})
			}
		}
		ps.Videos = append(ps.Videos, animClips...)

		// 4. Extract <video> elements.
		var videos []deckVideoDOM
		if vv, vErr := tab.eval(deckMeasureVideos); vErr == nil {
			var vids []deckVideoDOM
			if vRaw, _ := vv.(string); json.Unmarshal([]byte(vRaw), &vids) == nil && len(vids) > 0 {
				for _, vd := range vids {
					pv, reason := resolveDeckVideo(ctx, run.L, run.Artifact, sl.Path, vd, k)
					if reason != "" {
						if run.L.cfg.Log != nil {
							run.L.cfg.Log("warn", "deck pptx video skipped", fmt.Errorf("%s: %s: %s", sl.Title, vd.Src, reason))
						}
						losses.videos = append(losses.videos, fmt.Sprintf("«%s» (%s)", sl.Title, deckFileOf(vd.Src)))
						continue
					}
					pv.Step, pv.Enter = come(vd.Actor, ofStep(vd.Step), [4]float64{vd.X, vd.Y, vd.W, vd.H})
					ps.Videos = append(ps.Videos, pv)
					videos = append(videos, vd)
				}
				var away []int
				for _, vd := range videos {
					away = append(away, vd.Index)
				}
				if len(away) > 0 {
					_, _ = tab.eval(fmt.Sprintf(deckVideosAway, jsJSON(away)))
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
						pi.Step, pi.Enter = come(im.Actor, ofStep(im.Step), [4]float64{im.X, im.Y, im.W, im.H})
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
		var measured struct {
			Blocks []deckBlock `json:"blocks"`
			Links  []struct {
				X, Y, W, H  float64
				Href        string
				Step, Actor int
			} `json:"links"`
		}
		if err := json.Unmarshal([]byte(raw), &measured); err != nil {
			return fmt.Errorf("%s: %w", sl.Title, err)
		}
		hrefOf := func(href string) string {
			if href == "" || safePPTXHref(href) {
				return href
			}
			if to := deckPageLink(slides, sl.Path, href); to > 0 {
				return "#" + strconv.Itoa(to)
			}
			return ""
		}
		for _, l := range measured.Links {
			if href := hrefOf(l.Href); href != "" {
				step, enter := come(l.Actor, ofStep(l.Step), [4]float64{l.X, l.Y, l.W, l.H})
				ps.Links = append(ps.Links, pptxLink{X: l.X * k, Y: l.Y * k, W: l.W * k, H: l.H * k, Href: href, Step: step, Enter: enter})
			}
		}

		// 7. The picture under the slide, with what comes in and changes cut out of it.
		taken, err := tab.takeApart(motion, there, len(steps), sl, k, boardW, boardH)
		if err != nil {
			return fmt.Errorf("%s: %w", sl.Title, err)
		}
		ps.Picture, ps.Images = taken.base, append(taken.layers, ps.Images...)
		// 8. What lies over a video is laid over it in the file.
		for _, vd := range videos {
			over, ok, err := takeOver(tab, vd.Index, vd, k)
			if err != nil {
				return fmt.Errorf("%s: %w", sl.Title, err)
			}
			if ok {
				over.Step, over.Enter = come(vd.Actor, ofStep(vd.Step), [4]float64{vd.X, vd.Y, vd.W, vd.H})
				ps.Images = append(ps.Images, over)
			}
		}
		if banded {
			losses.shapes = true
			ps.At, ps.Back = [4]float64{dx, dy, float64(sl.W) * k, float64(sl.H) * k}, edgeColor(taken.base)
		}

		for _, b := range measured.Blocks {
			// Skip text that sits inside a captured looping CSS-animation video clip so it doesn't duplicate over the video.
			if len(animClips) > 0 && pointInAnyVideo(b.X+b.W/2, b.Y+b.H/2, animClips, k) {
				continue
			}
			for _, t := range b.texts(taken.words, motion, come) {
				if k != 1 {
					t.X, t.Y, t.W, t.H, t.LineH, t.Indent = t.X*k, t.Y*k, t.W*k, t.H*k, t.LineH*k, t.Indent*k
					for j := range t.Runs {
						t.Runs[j].Size *= k
						t.Runs[j].Spacing *= k
						if sh := t.Runs[j].Shadow; sh != nil {
							sh.X, sh.Y, sh.Blur = sh.X*k, sh.Y*k, sh.Blur*k
						}
					}
				}
				for j, r := range t.Runs {
					t.Runs[j].Href = hrefOf(r.Href)
					usedFonts.add(r)
				}
				ps.Texts = append(ps.Texts, t)
			}
		}
		if banded {
			for j := range ps.Texts {
				ps.Texts[j].X, ps.Texts[j].Y = ps.Texts[j].X+dx, ps.Texts[j].Y+dy
			}
			for j := range ps.Images {
				ps.Images[j].X, ps.Images[j].Y = ps.Images[j].X+dx, ps.Images[j].Y+dy
			}
			for j := range ps.Videos {
				ps.Videos[j].X, ps.Videos[j].Y = ps.Videos[j].X+dx, ps.Videos[j].Y+dy
			}
			for j := range ps.Links {
				ps.Links[j].X, ps.Links[j].Y = ps.Links[j].X+dx, ps.Links[j].Y+dy
			}
		}
		deck.Slides = append(deck.Slides, ps)
		run.Progress(0.85 * float64(i+1) / float64(len(slides)))
	}

	// Embed all local/kit web fonts used across the slides.
	tab.bringFonts(allFontFaces, usedFonts)
	deck.Fonts, losses.fonts = buildPPTXFonts(run.L, run.Artifact, allFontFaces, usedFonts)
	losses.tell(run, usedFonts, deck.Fonts)
	run.Progress(0.95)

	var buf bytes.Buffer
	if err := writePPTX(&buf, deck); err != nil {
		return err
	}
	return os.WriteFile(run.Out, buf.Bytes(), 0o666)
}
