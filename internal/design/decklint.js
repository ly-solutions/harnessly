// Reads one slide as it is drawn and answers {findings, facts}: the defects a machine can see (decklint.go words them
// and compares the facts of the slides with each other). Run in the slide's page at the slide's own size.
(() => {
  const W = innerWidth;
  const H = innerHeight;
  // Sizes are said for a slide 1920 px wide, whatever the board's own width is.
  const unit = 1920 / W;
  const findings = [];
  const seen = new Set();
  const add = (rule, el, text, n, limit) => {
    const block = blockOf(el);
    const key = rule + '|' + block + '|' + text;
    if (seen.has(key) || findings.filter((f) => f.rule === rule).length >= 6) return;
    seen.add(key);
    findings.push({ rule, block, text: text.slice(0, 80), n: Math.round((n || 0) * 10) / 10, limit: limit || 0 });
  };
  const blockOf = (el) => {
    const b = el && el.closest ? el.closest('[data-block]') : null;
    return b ? b.getAttribute('data-block').slice(0, 60) : '';
  };
  // A picture of an interface drawn in HTML keeps its own small type.
  const inMock = (el) => !!el.closest('[data-mock]');
  // A slide's number is a mark, not something to read.
  const NUMBER = /^[\s\d./:–—-]{1,7}$/;
  const squash = (s) => s.replace(/\s+/g, ' ').trim();

  const rgba = (c) => {
    const m = String(c).match(/^rgba?\(([^)]+)\)/);
    if (!m) return null;
    const p = m[1].split(/[\s,/]+/).map(Number);
    return { r: p[0], g: p[1], b: p[2], a: p.length > 3 ? p[3] : 1 };
  };

  const shownCache = new Map();
  const shown = (el) => {
    if (!el || el === document.documentElement) return true;
    if (shownCache.has(el)) return shownCache.get(el);
    const s = getComputedStyle(el);
    const ok = s.display !== 'none' && s.visibility !== 'hidden' && Number(s.opacity) > 0.05 && shown(el.parentElement);
    shownCache.set(el, ok);
    return ok;
  };
  const scaleOf = (el) => {
    if (el instanceof SVGElement) {
      const m = el.getScreenCTM && el.getScreenCTM();
      return m ? Math.hypot(m.a, m.b) : 1;
    }
    let k = 1;
    for (let p = el; p; p = p.parentElement) {
      const t = getComputedStyle(p).transform;
      if (t && t !== 'none') {
        const m = new DOMMatrix(t);
        k *= Math.hypot(m.a, m.b);
      }
    }
    return k;
  };
  const turned = (el) => {
    for (let p = el; p; p = p.parentElement) {
      const s = getComputedStyle(p);
      if (s.rotate && s.rotate !== 'none') return true;
      if (s.transform !== 'none') {
        const m = new DOMMatrix(s.transform);
        if (Math.abs(m.b) > 0.01 || !m.is2D) return true;
      }
    }
    return false;
  };

  // ---- the text of the slide, by the element that holds it

  const texts = [];
  const byBlock = new Map();
  const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    const el = node.parentElement;
    const text = squash(node.nodeValue);
    if (!text || !el || /^(SCRIPT|STYLE|NOSCRIPT|TEMPLATE|TITLE|DESC)$/i.test(el.tagName) || !shown(el)) continue;
    const range = document.createRange();
    range.selectNodeContents(node);
    const rects = [...range.getClientRects()].filter((r) => r.width > 1 && r.height > 1);
    if (!rects.length) continue;
    const s = getComputedStyle(el);
    const size = parseFloat(s.fontSize) * scaleOf(el) * unit;
    let holder = el;
    while (holder.parentElement && /^(inline|contents)$/.test(getComputedStyle(holder).display)) holder = holder.parentElement;
    if (el instanceof SVGElement) holder = el.closest('text') || el;
    const t = { el, holder, text, rects, size, style: s };
    texts.push(t);
    const group = byBlock.get(holder) || { holder, text: '', rects: [], size: 0, items: [] };
    group.text = squash(group.text + ' ' + text);
    group.rects.push(...rects);
    group.size = Math.max(group.size, size);
    group.items.push(t);
    byBlock.set(holder, group);
  }
  const boxOf = (rects) => {
    const l = Math.min(...rects.map((r) => r.left));
    const t = Math.min(...rects.map((r) => r.top));
    const r = Math.max(...rects.map((q) => q.right));
    const b = Math.max(...rects.map((q) => q.bottom));
    return { left: l, top: t, right: r, bottom: b, width: r - l, height: b - t };
  };
  const groups = [...byBlock.values()].map((g) => ({ ...g, box: boxOf(g.rects) }));

  // ---- off the slide, cut off, too close to the edge

  const slop = 3 / unit;
  for (const g of groups) {
    // A line's box is taller than its letters.
    const lead = Math.min(g.rects[0].height * 0.2, g.box.height / 2);
    const b = { ...g.box, top: g.box.top + lead, bottom: g.box.bottom - lead };
    if (b.left < -slop || b.top < -slop || b.right > W + slop || b.bottom > H + slop) {
      add('off-slide', g.holder, g.text, Math.max(-b.left, -b.top, b.right - W, b.bottom - H) * unit);
      continue;
    }
    let cut = 0;
    for (let p = g.holder; p && p !== document.body; p = p.parentElement) {
      const s = getComputedStyle(p);
      if (s.overflowX === 'visible' && s.overflowY === 'visible') continue;
      const r = p.getBoundingClientRect();
      if (s.overflowX !== 'visible') cut = Math.max(cut, r.left - b.left, b.right - r.right);
      if (s.overflowY !== 'visible') cut = Math.max(cut, r.top - b.top, b.bottom - r.bottom);
    }
    if (cut > slop * 2 && !turned(g.holder) && !inMock(g.holder)) add('cut-off', g.holder, g.text, cut * unit);
    // Out of the box drawn for it: a card shorter than its words.
    for (let p = g.holder; p && p !== document.body && !turned(g.holder) && !inMock(g.holder); p = p.parentElement) {
      const c = rgba(getComputedStyle(p).backgroundColor);
      const r = p.getBoundingClientRect();
      if (!c || c.a < 0.03 || r.width * unit < 60) continue;
      const out = Math.max(r.left - b.left, b.right - r.right, r.top - b.top, b.bottom - r.bottom);
      if (r.width * r.height < W * H * 0.9 && out * unit > 8) add('spill', g.holder, g.text, out * unit);
      break;
    }
    const edge = Math.min(b.left, b.top, W - b.right, H - b.bottom) * unit;
    if (edge < 36 && !NUMBER.test(g.text) && !inMock(g.holder) && !turned(g.holder)) add('edge', g.holder, g.text, Math.max(0, edge), 36);
  }

  // ---- a number torn apart by the end of a line

  const TORN = /\d (?=\d{3}(?!\d)|[%₽$€]|(?:млн|млрд|тыс)(?!\p{L}))/gu;
  for (const t of texts) {
    if (t.rects.length < 2 || t.el instanceof SVGElement) continue;
    for (const node of t.el.childNodes) {
      if (node.nodeType !== 3 || squash(node.nodeValue) !== t.text) continue;
      for (const m of node.nodeValue.matchAll(TORN)) {
        const at = (i) => {
          const r = document.createRange();
          r.setStart(node, i);
          r.setEnd(node, i + 1);
          return r.getBoundingClientRect();
        };
        const a = at(m.index);
        if (at(m.index + 2).top - a.top > a.height * 0.5) add('broken-number', t.el, node.nodeValue.slice(Math.max(0, m.index - 6), m.index + 8).trim());
      }
    }
  }

  // ---- small type

  for (const t of texts) {
    if (inMock(t.el) || NUMBER.test(t.text)) continue;
    const y = t.rects[0].top / H;
    const strip = y > 0.9 || y < 0.08;
    const limit = strip ? 22 : 28;
    if (t.size < limit - 0.5) add('small-text', t.el, t.text, t.size, limit);
  }

  // ---- text over text, text under a picture

  for (let i = 0; i < groups.length; i++) {
    for (let j = i + 1; j < groups.length; j++) {
      const a = groups[i];
      const b = groups[j];
      if (a.holder.contains(b.holder) || b.holder.contains(a.holder) || inMock(a.holder) || inMock(b.holder)) continue;
      if (a.holder.closest('[aria-hidden="true"]') || b.holder.closest('[aria-hidden="true"]')) continue;
      let hit = 0;
      for (const p of a.rects) {
        for (const q of b.rects) {
          // The line's box is taller than its letters: only the middle of it counts.
          const w = Math.min(p.right, q.right) - Math.max(p.left, q.left);
          const h = Math.min(p.bottom - p.height * 0.22, q.bottom - q.height * 0.22) - Math.max(p.top + p.height * 0.22, q.top + q.height * 0.22);
          if (w * unit > 6 && h * unit > 4) hit = Math.max(hit, Math.min(w, h));
        }
      }
      if (hit) add('overlap', a.holder, a.text.slice(0, 38) + ' ↔ ' + b.text.slice(0, 38), hit * unit);
    }
  }
  const reach = document.createElement('style');
  reach.textContent = '*{pointer-events:auto!important}';
  document.head.append(reach);
  const over = (top, under) => ({
    r: top.r * top.a + under.r * (1 - top.a),
    g: top.g * top.a + under.g * (1 - top.a),
    b: top.b * top.a + under.b * (1 - top.a),
    a: 1,
  });
  const lum = (c) => {
    const f = (v) => ((v /= 255) <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
    return 0.2126 * f(c.r) + 0.7152 * f(c.g) + 0.0722 * f(c.b);
  };
  const ratio = (a, b) => (Math.max(lum(a), lum(b)) + 0.05) / (Math.min(lum(a), lum(b)) + 0.05);
  const solid = (el) => {
    if (/^(IMG|VIDEO|IFRAME)$/.test(el.tagName)) return true;
    const c = rgba(getComputedStyle(el).backgroundColor);
    return !!c && c.a > 0.9;
  };
  for (const g of groups) {
    if (inMock(g.holder)) continue;
    let covered = 0;
    let points = 0;
    for (const r of g.rects) {
      for (const k of [0.04, 0.35, 0.65, 0.96]) {
        const x = r.left + r.width * k;
        const y = r.top + r.height / 2;
        if (x < 0 || y < 0 || x >= W || y >= H) continue;
        points++;
        for (const el of document.elementsFromPoint(x, y)) {
          if (g.holder.contains(el) || el.contains(g.holder)) break;
          if (solid(el)) {
            covered++;
            break;
          }
        }
      }
    }
    if (points && covered / points >= 0.12) add('covered', g.holder, g.text, (covered / points) * 100);
  }

  // ---- a caption on a line of a drawing: neither on the shape nor clear of it

  const shapes = [...document.querySelectorAll('svg :is(path,line,polyline,polygon,rect,circle,ellipse)')]
    .filter((el) => !el.closest('defs,clipPath,mask,pattern,symbol,marker,[data-mock]') && shown(el) && getComputedStyle(el).stroke !== 'none' && el.getScreenCTM())
    .slice(0, 400)
    .map((el) => {
      const s = getComputedStyle(el);
      const wide = parseFloat(s.strokeWidth) * scaleOf(el);
      return { el, wide, r: el.getBoundingClientRect(), to: el.getScreenCTM().inverse(), faint: Number(s.strokeOpacity) < 0.15 };
    })
    .filter((s) => s.wide > 0.4 && !s.faint);
  for (const g of groups) {
    if (inMock(g.holder) || g.holder.closest('[aria-hidden="true"]:not(svg)')) continue;
    for (const s of shapes) {
      const b = g.box;
      if (s.r.right + s.wide < b.left || s.r.left - s.wide > b.right || s.r.bottom + s.wide < b.top || s.r.top - s.wide > b.bottom) continue;
      if (s.wide * unit > g.size * 0.8) continue; // a thick line or a dot is a ground
      let hit = 0;
      let all = 0;
      let middle = 0;
      let across = 0;
      for (const r of g.rects) {
        const cols = Math.min(60, Math.max(4, Math.ceil(r.width / Math.max(2, s.wide * 0.8))));
        for (const k of [0.24, 0.34, 0.42, 0.5, 0.58, 0.66, 0.74]) {
          for (let i = 0; i <= cols; i++) {
            const x = r.left + (r.width * i) / cols;
            const y = r.top + r.height * k;
            all++;
            if (k === 0.5) across++;
            if (!s.el.isPointInStroke(new DOMPoint(x, y).matrixTransform(s.to))) continue;
            // Under a box of its own the text does not meet the line.
            const stack = document.elementsFromPoint(x, y);
            const at = stack.indexOf(s.el);
            if (at < 0 || stack.slice(0, at).some((e) => !(e instanceof SVGElement) && solid(e))) continue;
            hit++;
            if (k === 0.5) middle++;
          }
        }
      }
      // A line as long as the text and through all of it crosses it out on purpose.
      const struck = middle / across >= 0.8 && s.r.width < b.width * 1.4;
      if (hit && hit / all < 0.5 && !struck) add('touch', g.holder, g.text, (hit / all) * 100);
    }
  }

  // ---- contrast, where the ground under the letters is a plain colour

  for (const t of texts) {
    if (inMock(t.el)) continue;
    const svg = t.el instanceof SVGElement;
    if (t.style.webkitTextFillColor === 'rgba(0, 0, 0, 0)' || t.style.backgroundClip === 'text') {
      add('gradient-text', t.el, t.text);
      continue;
    }
    const r = t.rects[0];
    const stack = document.elementsFromPoint(Math.min(W - 1, Math.max(0, r.left + Math.min(r.width / 2, 40))), Math.min(H - 1, Math.max(0, r.top + r.height / 2)));
    let at = stack.indexOf(t.el);
    if (at < 0) at = stack.findIndex((el) => el.contains(t.el));
    if (at < 0) continue;
    const layers = [];
    let known = true;
    for (const el of stack.slice(at)) {
      const s = getComputedStyle(el);
      if (/^(IMG|VIDEO|CANVAS|IFRAME)$/.test(el.tagName) || s.backgroundImage !== 'none' || s.filter !== 'none' || s.mixBlendMode !== 'normal') {
        known = false;
        break;
      }
      let c = null;
      if (el instanceof SVGElement && !(el instanceof SVGSVGElement)) {
        if (el === t.el || el.closest('text')) continue;
        // A letter on a thick line or dot: which of the two is under it cannot be told from here.
        if (s.stroke !== 'none' && parseFloat(s.strokeWidth) * scaleOf(el) * unit > t.size * 0.8) known = false;
        c = rgba(s.fill);
        if (!c && s.fill !== 'none') known = false;
        if (c) c = { ...c, a: c.a * Number(s.fillOpacity) * Number(s.opacity) };
      } else {
        c = rgba(s.backgroundColor);
        if (!c) known = false;
      }
      if (!known) break;
      if (c && c.a > 0) layers.push(c);
      if (c && c.a > 0.99) break;
    }
    let ink = rgba(svg ? t.style.fill : t.style.color);
    if (!known || !ink) continue;
    let ground = { r: 255, g: 255, b: 255, a: 1 };
    for (const c of layers.reverse()) ground = over(c, ground);
    let fade = 1;
    for (let p = t.el; p; p = p.parentElement) fade *= Number(getComputedStyle(p).opacity);
    ink = over({ ...ink, a: ink.a * fade }, ground);
    const big = t.size >= 32;
    const limit = big ? 3 : 4.5;
    const got = ratio(ink, ground);
    if (got < limit - 0.05) add('contrast', t.el, t.text, got, limit);
  }
  reach.remove();

  // ---- what gives a machine-made slide away

  for (const t of texts) {
    if (inMock(t.el)) continue;
    const m = t.text.match(/\p{Emoji_Presentation}|\p{Extended_Pictographic}️/u);
    if (m) add('emoji', t.el, t.text);
    if (/‹[^›]*›/.test(t.text) || /lorem ipsum/i.test(t.text)) add('placeholder', t.el, t.text);
  }

  // A place for a picture nobody has put in: on the slide it is a grey box.
  for (const el of document.querySelectorAll('[data-image-slot]')) {
    const r = el.getBoundingClientRect();
    if (!shown(el) || r.width * unit < 40 || getComputedStyle(el).backgroundImage !== 'none') continue;
    if (!el.querySelector('img[src]:not([src=""]),svg,video,canvas') && !el.matches('img[src]:not([src=""])')) add('empty-picture', el, '');
  }

  const free = groups.filter((g) => !inMock(g.holder) && !g.holder.closest('[aria-hidden="true"]'));
  const heading = free.filter((g) => /^H[1-3]$/.test(g.holder.tagName)).sort((a, b) => b.size - a.size)[0];
  const biggest = [...free].sort((a, b) => b.size - a.size)[0];
  const title = heading || biggest;

  const words = free.filter((g) => !g.holder.closest('table')).reduce((n, g) => n + g.text.split(' ').filter((w) => /[\p{L}\p{N}]/u.test(w)).length, 0);
  if (words > 60) add('wordy', title && title.holder, title ? title.text : '', words, 60);

  // One size for everything: nothing says what to read first.
  if (free.length > 2 && biggest) {
    // Names of one large size are one thing: the rest is what is smaller.
    const rest = free.map((g) => g.size).filter((s) => s < biggest.size * 0.95).sort((a, b) => a - b);
    const mid = rest.length ? rest[Math.floor(rest.length / 2)] : biggest.size;
    if (biggest.size / mid < 1.45) add('flat', biggest.holder, biggest.text, biggest.size / mid, 1.45);
  }

  // The little label over a title.
  let kicker = '';
  if (title) {
    for (const g of free) {
      if (g === title || g.size > title.size * 0.55 || g.text.length > 70) continue;
      const s = g.items[0].style;
      const caps = s.textTransform === 'uppercase' || (/\p{Lu}{3}/u.test(g.text) && g.text === g.text.toUpperCase());
      const spaced = parseFloat(s.letterSpacing) > parseFloat(s.fontSize) * 0.03;
      const above = g.box.bottom <= title.box.top + 4 && title.box.top - g.box.bottom < 150 / unit;
      if (above && (caps || spaced)) kicker = g.text;
    }
  }

  // A title with a part of it in another colour.
  let tinted = false;
  if (title) tinted = new Set(title.items.map((t) => t.style.color)).size > 1;

  // Cards: boxes with a ground or a border of their own and text in them; three alike make a grid.
  const slideGround = (() => {
    const el = document.elementsFromPoint(4, H / 2).find((e) => (rgba(getComputedStyle(e).backgroundColor) || { a: 0 }).a > 0.9);
    return el ? getComputedStyle(el).backgroundColor : 'rgb(255, 255, 255)';
  })();
  const cards = [];
  const pills = [];
  for (const el of document.querySelectorAll('x-dc *, #dc-root *, body *')) {
    if (el instanceof SVGElement || !shown(el) || inMock(el) || cards.some((c) => c.el === el) || !el.textContent.trim()) continue;
    const s = getComputedStyle(el);
    const r = el.getBoundingClientRect();
    if (r.width < 20 || r.height < 12) continue;
    const bg = rgba(s.backgroundColor);
    const filled = (!!bg && bg.a > 0.02 && s.backgroundColor !== slideGround) || /gradient/.test(s.backgroundImage);
    const sides = [s.borderTopWidth, s.borderRightWidth, s.borderBottomWidth, s.borderLeftWidth].filter((w) => parseFloat(w) > 0).length;
    if (!filled && sides < 4) continue;
    const radius = parseFloat(s.borderTopLeftRadius) || 0;
    const letters = squash(el.textContent).length;
    if (r.height * unit < 72 && radius >= r.height / 2 - 1 && letters > 2 && letters < 48 && r.width > r.height * 1.5) {
      pills.push(el);
      continue;
    }
    if (r.width * unit > 160 && r.height * unit > 90 && r.width * r.height < W * H * 0.6) cards.push({ el, r });
  }
  let grid = 0;
  for (const c of cards) {
    const like = cards.filter((d) => !c.el.contains(d.el) || c.el === d.el).filter((d) => Math.abs(d.r.width - c.r.width) < c.r.width * 0.06 && Math.abs(d.r.height - c.r.height) < c.r.height * 0.12);
    grid = Math.max(grid, like.length);
  }
  const nested = cards.filter((c) => cards.some((d) => d.el !== c.el && d.el.contains(c.el)));
  if (nested.length >= 2) add('nested-cards', nested[0].el, squash(nested[0].el.textContent), nested.length);

  // The composition: which cells of a 12 × 7 grid hold a title, text, a picture or a box.
  const cells = new Array(84).fill('.');
  const mark = (r, ch) => {
    for (let y = 0; y < 7; y++) {
      for (let x = 0; x < 12; x++) {
        const cx = ((x + 0.5) * W) / 12;
        const cy = ((y + 0.5) * H) / 7;
        if (cx >= r.left && cx <= r.right && cy >= r.top && cy <= r.bottom) cells[y * 12 + x] = ch;
      }
    }
  };
  // How much of the slide under its title is boxes: the frame of a deck whose boxes are cut differently on every slide.
  let boxed = 0;
  if (title) {
    let all = 0;
    for (let y = Math.max(title.box.bottom, H * 0.2) + 8; y < H * 0.92; y += H / 40) {
      for (let x = W * 0.07; x < W * 0.94; x += W / 40) {
        all++;
        if (cards.some((c) => x >= c.r.left && x <= c.r.right && y >= c.r.top && y <= c.r.bottom)) boxed++;
      }
    }
    boxed = all ? Math.round((boxed / all) * 100) : 0;
  }
  for (const c of cards) mark(c.r, 'c');
  for (const el of document.querySelectorAll('img,video,canvas,svg,[data-image-slot],[data-mock]')) {
    const r = el.getBoundingClientRect();
    if (shown(el) && r.width * unit > 120 && r.height * unit > 120) mark(r, 'p');
  }
  for (const g of free) {
    const y = g.box.top / H;
    if (y > 0.9 || (y < 0.08 && g.size < 36)) continue;
    mark({ ...g.box, top: g.box.top - 40 / unit, bottom: g.box.bottom + 40 / unit }, g === title ? 'T' : 't');
  }

  return {
    findings,
    facts: {
      title: title ? title.text.slice(0, 80) : '',
      titleX: title ? Math.round(title.box.left * unit) : -1,
      titleY: title ? Math.round(title.box.top * unit) : -1,
      titleSize: title ? Math.round(title.size) : 0,
      titleCentered: title ? getComputedStyle(title.holder).textAlign === 'center' : false,
      words,
      kicker,
      tinted,
      cards: grid,
      boxed,
      pills: pills.length,
      cells: cells.join(''),
    },
  };
})()
