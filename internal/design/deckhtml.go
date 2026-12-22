package design

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"os"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/locale"
)

// HTML export: one file that opens offline. Every slide is shown in the browser, taken as it stands (the page the
// board's engine built), with its styles, fonts and pictures written into it as data, its scripts left out; the
// slides go into one page as frames, with a little viewer (arrows, a counter, full screen) in front of them.

func init() {
	RegisterDeckExporter(DeckExportHTML, DeckExporter{Needs: []string{"chrome"}, Ext: "html", Run: runDeckHTML})
}

const (
	// deckHTMLMax bounds the file; deckSnapshotMax one slide's page, checked in the browser before it is sent over.
	deckHTMLMax     = 256 << 20
	deckSnapshotMax = 64 << 20
	// deckLongPage is by how much a page must outgrow a slide to be scrolled in the viewer.
	deckLongPage = 60
)

// deckSnapshot runs in a slide and gives back the page as one self-contained HTML text.
const deckSnapshotJS = `(async () => {
  const lost = new Set();
  const cache = new Map();
  const dataOf = (url) => {
    if (!cache.has(url)) {
      cache.set(url, fetch(url).then(async (r) => {
        if (!r.ok) throw new Error(r.status + ' ' + url);
        const b = await r.blob();
        return await new Promise((ok, no) => { const f = new FileReader(); f.onload = () => ok(f.result); f.onerror = () => no(f.error); f.readAsDataURL(b); });
      }).catch(() => { lost.add(url.split(/[?#]/)[0].split('/').pop() || url); return 'data:,'; }));
    }
    return cache.get(url);
  };
  const absolute = (u, base) => { try { return new URL(u, base).href; } catch (e) { return null; } };
  const URL_RE = /url\(\s*(?:"([^"]*)"|'([^']*)'|([^)"'\s]+))\s*\)/g;
  const inlineUrls = async (text, base) => {
    const found = [];
    text.replace(URL_RE, (m, a, b, c) => { found.push(a ?? b ?? c); return m; });
    const map = new Map();
    await Promise.all([...new Set(found)].map(async (u) => {
      if (!u || u.startsWith('data:') || u.startsWith('#')) return;
      const abs = absolute(u, base);
      if (abs) map.set(u, await dataOf(abs));
    }));
    return text.replace(URL_RE, (m, a, b, c) => {
      const u = a ?? b ?? c;
      return map.has(u) ? 'url("' + map.get(u) + '")' : m;
    });
  };
  // What a video or a canvas looked like: the picture put in its place is not reached by the rules written for its tag.
  const LOOK = ['display','position','top','right','bottom','left','z-index','float','box-sizing','width','height','min-width','min-height','max-width','max-height','margin','padding','border','border-radius','object-position','opacity','transform','transform-origin','filter','box-shadow','clip-path','mask','mix-blend-mode','grid-area','flex','align-self','justify-self','order','background-color','visibility','pointer-events'];
  const lookOf = (el) => {
    const s = el.ownerDocument.defaultView.getComputedStyle(el);
    return LOOK.map((p) => p + ':' + s.getPropertyValue(p)).join(';') + ';object-fit:' + (el.tagName === 'CANVAS' && s.objectFit === 'fill' ? 'fill' : s.objectFit);
  };
  const snap = async (document, depth) => {
  const view = document.defaultView;
  const unusedFace = (rule) => {
    const fam = rule.style.getPropertyValue('font-family').replace(/^["']|["']$/g, '');
    const weight = rule.style.getPropertyValue('font-weight') || 'normal';
    const style = rule.style.getPropertyValue('font-style') || 'normal';
    let same = 0, loaded = 0;
    document.fonts.forEach((f) => {
      if (f.family.replace(/^["']|["']$/g, '') === fam && f.weight === weight && f.style === style) { same++; if (f.status === 'loaded') loaded++; }
    });
    return same > 0 && loaded === 0;
  };
  const sheetText = async (sheet, out, seen) => {
    if (!sheet || seen.has(sheet)) return;
    seen.add(sheet);
    const base = sheet.href || document.baseURI;
    let rules;
    try { rules = sheet.cssRules; } catch (e) {
      // A stylesheet of another host (web fonts) does not show its rules: it is read again as text.
      try {
        const res = await fetch(sheet.href);
        if (!res.ok) throw new Error(String(res.status));
        const own = new CSSStyleSheet();
        own.replaceSync(await res.text());
        rules = own.cssRules;
      } catch (e) { lost.add(new URL(base).host); return; }
    }
    for (const rule of rules) {
      if (rule.type === 3) { await sheetText(rule.styleSheet, out, seen); continue; }
      if (rule.type === 5 && unusedFace(rule)) continue;
      out.push(await inlineUrls(rule.cssText, base));
    }
  };
  const css = [];
  const seen = new Set();
  for (const s of document.styleSheets) if (!s.disabled) await sheetText(s, css, seen);
  for (const s of document.adoptedStyleSheets || []) await sheetText(s, css, seen);

  document.querySelectorAll('canvas').forEach((c) => { try { c.setAttribute('data-snapshot', c.toDataURL('image/png')); c.setAttribute('data-snapshot-look', lookOf(c)); } catch (e) {} });
  document.querySelectorAll('video').forEach((v) => {
    v.setAttribute('data-snapshot-look', lookOf(v));
    if (v.getAttribute('poster') || !v.videoWidth) return;
    try {
      const c = document.createElement('canvas');
      c.width = v.videoWidth; c.height = v.videoHeight;
      c.getContext('2d').drawImage(v, 0, 0);
      v.setAttribute('data-snapshot', c.toDataURL('image/jpeg', 0.9));
    } catch (e) {}
  });
  // A frame inside the board is a page of its own, taken the same way; one of another host cannot be read.
  for (const f of document.querySelectorAll('iframe')) {
    let inner = null;
    try { inner = f.contentDocument; } catch (e) {}
    if (inner && inner.documentElement && depth < 3) f.setAttribute('data-snapshot', '<!doctype html>' + (await snap(inner, depth + 1)));
    else if (f.getAttribute('src')) lost.add(new URL(f.src, document.baseURI).host);
  }
  const root = document.documentElement.cloneNode(true);
  // Keep the hit regions of links between prototype pages. The exported boards stay script-free.
  const links = [];
  for (const anchor of document.querySelectorAll('a[href]')) {
    const href = anchor.getAttribute('href').trim();
    if (href.length > 600 || !(/^(?:sinopia:page\/|https?:|mailto:|tel:)/i.test(href) || (/\.dc\.html(?:[?#]|$)/i.test(href) && !/^(?:[a-z][a-z0-9+.-]*:|\/\/)/i.test(href)))) continue;
    for (const rect of anchor.getClientRects()) {
      if (rect.width > 0 && rect.height > 0) links.push([href,rect.left+view.scrollX,rect.top+view.scrollY,rect.width,rect.height]);
      if (links.length >= 500) break;
    }
    if (links.length >= 500) break;
  }
  root.setAttribute('data-offline-links', encodeURIComponent(JSON.stringify(links)));
  root.querySelectorAll('script,noscript,template,link,style,base,iframe:not([data-snapshot]),object,embed,[data-tk-library-bar]').forEach((n) => n.remove());
  root.querySelectorAll('meta[http-equiv]').forEach((n) => n.remove());
  const head = root.querySelector('head') || root.insertBefore(document.createElement('head'), root.firstChild);
  const style = document.createElement('style');
  style.textContent = css.join('\n');
  head.appendChild(style);
  const base = document.baseURI;
  const attr = async (el, name) => {
    const v = el.getAttribute(name);
    if (!v || v.startsWith('data:') || v.startsWith('#') || v.startsWith('blob:')) return;
    const abs = absolute(v, base);
    if (abs) el.setAttribute(name, await dataOf(abs));
  };
  const jobs = [];
  // still puts a picture in the place of an element that cannot live in a static page, at its size and place.
  const still = (el, src) => {
    const img = document.createElement('img');
    img.setAttribute('src', src);
    img.setAttribute('alt', el.getAttribute('aria-label') || '');
    img.className = el.getAttribute('class') || '';
    if (el.id) img.id = el.id;
    img.setAttribute('style', el.getAttribute('data-snapshot-look') || '');
    el.replaceWith(img);
  };
  const MAX_VIDEO_INLINE = 20 * 1024 * 1024;
  // Inline local <video> clips as data URIs when small enough so offline HTML keeps playable video;
  // fall back to a static poster <img> only if the clip cannot be fetched or is too large.
  for (const v of [...root.querySelectorAll('video')]) {
    const srcEl = v.getAttribute('src') ? v : v.querySelector('source[src]');
    const rawSrc = srcEl ? (srcEl.getAttribute('src') || '') : '';
    const rawPoster = v.getAttribute('poster') || '';
    const absSrc = rawSrc && !rawSrc.startsWith('data:') && !rawSrc.startsWith('blob:') ? absolute(rawSrc, base) : null;
    jobs.push((async () => {
      if (rawPoster && !rawPoster.startsWith('data:') && !rawPoster.startsWith('blob:')) {
        const absP = absolute(rawPoster, base);
        if (absP) v.setAttribute('poster', await dataOf(absP));
      }
      let embedded = rawSrc.startsWith('data:');
      if (absSrc) {
        try {
          const r = await fetch(absSrc);
          if (r.ok) {
            const b = await r.blob();
            if (b.size > 0 && b.size <= MAX_VIDEO_INLINE) {
              const durl = await new Promise((ok, no) => { const f = new FileReader(); f.onload = () => ok(f.result); f.onerror = () => no(f.error); f.readAsDataURL(b); });
              v.setAttribute('src', durl);
              v.querySelectorAll('source').forEach((s) => s.remove());
              if (!v.hasAttribute('controls')) { v.setAttribute('autoplay', ''); v.setAttribute('muted', ''); v.setAttribute('playsinline', ''); }
              embedded = true;
            }
          }
        } catch (_) {}
      }
      if (embedded) return;
      const src = v.getAttribute('poster') || v.getAttribute('data-snapshot');
      if (src) still(v, src); else v.remove();
    })());
  }
  root.querySelectorAll('iframe').forEach((f) => {
    const page = f.getAttribute('data-snapshot');
    for (const a of [...f.attributes]) if (!['class', 'style', 'id', 'width', 'height', 'title'].includes(a.name)) f.removeAttribute(a.name);
    f.setAttribute('sandbox', '');
    f.setAttribute('data-page', page);
  });
  root.querySelectorAll('img[src],image[href],image[*|href],use[href]').forEach((el) => {
    if (el.tagName === 'use') { const h = el.getAttribute('href'); if (h && !h.startsWith('#') && !h.startsWith('data:')) jobs.push(attr(el, 'href')); return; }
    jobs.push(attr(el, el.hasAttribute('src') ? 'src' : 'href'));
  });
  root.querySelectorAll('img[srcset],source').forEach((el) => { el.removeAttribute('srcset'); if (el.tagName === 'SOURCE') el.remove(); });
  root.querySelectorAll('audio').forEach((el) => el.remove());
  root.querySelectorAll('canvas[data-snapshot]').forEach((c) => still(c, c.getAttribute('data-snapshot')));
  root.querySelectorAll('[style*="url("]').forEach((el) => {
    jobs.push(inlineUrls(el.getAttribute('style'), base).then((t) => el.setAttribute('style', t)));
  });
  await Promise.all(jobs);
  // The page is shown as a picture, never run: nothing in it may act.
  const BAD_URL = /^\s*(javascript|vbscript|data\s*:\s*text\/html)/i;
  const BAD_TAGS = 'animate,animatetransform,animatemotion,set,handler,listener,foreignobject,meta[http-equiv],form,frame,frameset,applet,portal,dialog';
  root.querySelectorAll(BAD_TAGS).forEach((n) => n.remove());
  for (const el of root.querySelectorAll('*')) {
    for (const a of [...el.attributes]) {
      const name = a.name.toLowerCase();
      if (name.startsWith('on') || name === 'srcdoc' || name === 'formaction' || name === 'action') { el.removeAttribute(a.name); continue; }
      if ((name === 'href' || name === 'xlink:href' || name === 'src' || name === 'poster' || name === 'data') && BAD_URL.test(a.value.replace(/[\u0000-\u0020]+/g, ''))) el.removeAttribute(a.name);
    }
  }
  // Written last: srcdoc is what the clean-up above takes away from the board's own frames.
  root.querySelectorAll('[data-snapshot],[data-snapshot-look]').forEach((n) => { n.removeAttribute('data-snapshot'); n.removeAttribute('data-snapshot-look'); });
  root.querySelectorAll('iframe[data-page]').forEach((f) => { f.setAttribute('srcdoc', f.getAttribute('data-page')); f.removeAttribute('data-page'); });
  // Leave the page as it was.
  document.querySelectorAll('[data-snapshot],[data-snapshot-look]').forEach((n) => { n.removeAttribute('data-snapshot'); n.removeAttribute('data-snapshot-look'); });
  return root.outerHTML;
  };
  const html = '<!doctype html>' + (await snap(document, 0));
  if (html.length > MAXLEN) throw new Error(TOOBIG);
  return JSON.stringify({ html, lost: [...lost] });
})()`

// deckViewer is the page the slides stand in.
const deckViewerHead = `<!doctype html><html lang="%s"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>%s</title><style>
html,body{margin:0;height:100%%;background:#0b0b0d;overflow:hidden;font:13px system-ui,sans-serif;color:#fff}
html.long{overflow-y:auto}html.long body{overflow:visible}
#st{position:absolute;left:0;top:0;transform-origin:0 0}
.f{position:absolute;left:0;top:0;border:0;background:#fff;opacity:0;pointer-events:none;transition:opacity .25s ease-out}
.f[data-on]{opacity:1}
.hotspot{position:absolute;background:transparent;border:0;cursor:pointer}
.hotspot:focus-visible{outline:2px solid Highlight}
#bar{position:fixed;left:0;right:0;bottom:0;display:flex;justify-content:center;align-items:center;gap:12px;padding:10px;opacity:0;transition:opacity .25s ease-out}
body:hover #bar,#bar:focus-within{opacity:1}
#bar button{font:inherit;color:#fff;background:rgba(255,255,255,.14);border:0;border-radius:8px;padding:6px 12px;cursor:pointer}
#bar button:hover{background:rgba(255,255,255,.26)}
#n{min-width:64px;text-align:center;font-variant-numeric:tabular-nums}
</style></head><body><div id="st">`

const deckViewerTail = `</div><div id="bar"><button id="p" type="button" aria-label="%s">&#8592;</button><span id="n"></span><button id="x" type="button" aria-label="%s">&#8594;</button><button id="z" type="button">%s</button></div>
<script>(function(){
var fs=[].slice.call(document.querySelectorAll('.f')),st=document.getElementById('st'),n=document.getElementById('n'),at=0;
function fit(){var f=fs[at],w=+f.getAttribute('data-w'),h=+f.getAttribute('data-h'),long=f.hasAttribute('data-long');
document.documentElement.className=long?'long':'';
var room=long?document.documentElement.clientWidth:innerWidth,s=long?Math.min(1,room/w):Math.min(innerWidth/w,innerHeight/h);
st.style.width=w+'px';st.style.height=h+'px';st.style.transform='translate('+(room-w*s)/2+'px,'+(long?0:(innerHeight-h*s)/2)+'px) scale('+s+')';}
function hotspots(f){
  st.querySelectorAll('.hotspot').forEach(function(b){b.remove()});
  // Only the serialized hit regions are needed; parsing the entire snapshot would decode every embedded image.
  var raw=(f.getAttribute('srcdoc')||'').match(/<html\b[^>]*?\sdata-offline-links="([^"]*)"/i);
  if(!raw)return;
  var links;try{links=JSON.parse(decodeURIComponent(raw[1]))}catch(e){return}
  if(!Array.isArray(links))return;
  links.slice(0,500).forEach(function(link){
    if(!Array.isArray(link)||typeof link[0]!=='string'||!link.slice(1).every(Number.isFinite))return;
    var href=link[0],to;
    if(/^(https?:|mailto:|tel:)/i.test(href)){
      var out=document.createElement('a');out.className='hotspot';out.href=href;out.target='_blank';out.rel='noopener noreferrer';out.setAttribute('aria-label',href);
      ['left','top','width','height'].forEach(function(prop,k){out.style[prop]=link[k+1]+'px'});st.appendChild(out);return;
    }
    try{
      if(/^sinopia:page\//i.test(href)){
        var name=decodeURIComponent(href.slice(13).split(/[?#]/)[0]);
        to=fs.findIndex(function(page){return page.title===name||page.dataset.path===name||page.dataset.path.replace(/\.dc\.html$/i,'')===name});
      }else{
        var url=new URL(href,new URL(f.dataset.path,'https://offline.invalid/'));
        if(url.origin!=='https://offline.invalid')return;
        var path=decodeURIComponent(url.pathname.slice(1));
        to=fs.findIndex(function(page){return page.dataset.path===path});
      }
    }catch(e){return}
    if(to<0)return;
    var b=document.createElement('button');b.className='hotspot';b.setAttribute('aria-label',fs[to].title||fs[to].dataset.path);
    ['left','top','width','height'].forEach(function(prop,k){b.style[prop]=link[k+1]+'px'});
    b.onclick=function(){go(to)};st.appendChild(b);
  });
}
// The videos of the slide in sight play, the others wait; one with controls plays when it is pressed.
function videos(f,on){
  var d;try{d=f.contentDocument}catch(e){}
  if(!d)return;
  [].forEach.call(d.querySelectorAll('video'),function(v){
    if(!on){v.pause();return}
    var play=function(){var p=v.play();if(p)p.catch(function(){})};
    if(v.autoplay){v.muted=true;play();return}
    var r=v.getBoundingClientRect(),b=document.createElement('button');b.className='hotspot';b.setAttribute('aria-label',v.getAttribute('aria-label')||'Video');
    b.style.left=r.left+'px';b.style.top=r.top+'px';b.style.width=r.width+'px';b.style.height=r.height+'px';
    b.onclick=function(){if(v.paused)play();else v.pause()};st.appendChild(b);
  });
}
function go(i){at=Math.max(0,Math.min(fs.length-1,i));fs.forEach(function(f,k){if(k===at)f.setAttribute('data-on','');else f.removeAttribute('data-on');});
n.textContent=(at+1)+' / '+fs.length;hotspots(fs[at]);fs.forEach(function(f,k){videos(f,k===at)});fit();scrollTo(0,0);try{history.replaceState(null,'','#'+(at+1));}catch(e){}}
document.getElementById('p').onclick=function(){go(at-1)};document.getElementById('x').onclick=function(){go(at+1)};
document.getElementById('z').onclick=function(){if(document.fullscreenElement)document.exitFullscreen();else document.documentElement.requestFullscreen&&document.documentElement.requestFullscreen()};
addEventListener('keydown',function(e){var k=e.key;if(k==='ArrowRight'||k==='PageDown'||k===' ')go(at+1);else if(k==='ArrowLeft'||k==='PageUp')go(at-1);else if(k==='Home')go(0);else if(k==='End')go(fs.length-1);else if(k==='f'||k==='F')document.getElementById('z').click();else return;e.preventDefault()});
addEventListener('resize',fit);
fs.forEach(function(f,k){f.style.width=f.getAttribute('data-w')+'px';f.style.height=f.getAttribute('data-h')+'px';f.addEventListener('load',function(){if(k===at)go(at)})});
go(Math.max(0,(parseInt(location.hash.slice(1),10)||1)-1));
})();</script></body></html>`

var srcdocEscape = strings.NewReplacer("&", "&amp;", `"`, "&quot;")

// deckSnapshot is a slide's page, taken in the browser; a page over the limit is refused there, before it is sent.
func deckSnapshot() string {
	return strings.NewReplacer("MAXLEN", strconv.Itoa(deckSnapshotMax), "TOOBIG",
		jsString(locale.Pick("the slide is too big for one HTML file", "слайд слишком велик для одного HTML-файла"))).Replace(deckSnapshotJS)
}

// takeSnapshot is the slide in the tab as one page; the job is told what could not be written into it.
func takeSnapshot(tab *deckTab, sl deckSlideSrc, script string, run DeckExportRun) (string, error) {
	v, err := tab.eval(script)
	if err != nil {
		return "", fmt.Errorf("%s: %w", sl.Title, err)
	}
	var got struct {
		HTML string   `json:"html"`
		Lost []string `json:"lost"`
	}
	raw, _ := v.(string)
	if json.Unmarshal([]byte(raw), &got) != nil || got.HTML == "" {
		return "", fmt.Errorf("%s: %s", sl.Title, locale.Pick("the slide gave no page", "слайд не отдал страницу"))
	}
	run.lacking(sl.Title, nil, got.Lost)
	return got.HTML, nil
}

// deckFrame is a slide's frame. The page in it is only to be looked at: the frame has no right to run a script. It is of
// the viewer's origin for the viewer to play its videos: a sandboxed page plays none by itself.
func deckFrame(sl deckSlideSrc, page string) string {
	long := ""
	if sl.Fluid && sl.H > deckDefaultH*sl.W/deckDefaultW+deckLongPage {
		// A page longer than the screen is scrolled, not shrunk to a strip.
		long = " data-long"
	}
	return fmt.Sprintf(`<iframe class="f" sandbox="allow-same-origin"%s data-w="%d" data-h="%d" data-path="%s" title="%s" srcdoc="%s"></iframe>`, long, sl.W, sl.H,
		html.EscapeString(sl.Path), html.EscapeString(sl.Title), srcdocEscape.Replace(page))
}

func deckViewerOpen(title string) string {
	return fmt.Sprintf(deckViewerHead, locale.Pick("en", "ru"), html.EscapeString(title))
}

func deckViewerClose() string {
	return fmt.Sprintf(deckViewerTail, locale.Pick("Previous slide", "Предыдущий слайд"), locale.Pick("Next slide", "Следующий слайд"),
		locale.Pick("Full screen", "Во весь экран"))
}

// runDeckHTML writes the file as the slides come, so that a big deck is never held whole in memory.
func runDeckHTML(ctx context.Context, run DeckExportRun) error {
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
	out, err := os.Create(run.Out)
	if err != nil {
		return err
	}
	defer out.Close()
	w := bufio.NewWriterSize(out, 1<<20)
	total := 0
	write := func(s string) error {
		total += len(s)
		if total > deckHTMLMax {
			return fmt.Errorf("%s", locale.Pick("The deck is too big for one HTML file", "Презентация слишком велика для одного HTML-файла"))
		}
		_, err := w.WriteString(s)
		return err
	}
	script := deckSnapshot()
	// One board is its page itself, as a browser would save it: no viewer around it.
	if run.Board != "" {
		sl := slides[0]
		if err := run.show(ctx, tab, &sl, 1); err != nil {
			return err
		}
		page, err := takeSnapshot(tab, sl, script, run)
		if err != nil {
			return err
		}
		if err := write(page); err != nil {
			return err
		}
		if err := w.Flush(); err != nil {
			return err
		}
		return out.Close()
	}
	if err := write(deckViewerOpen(title)); err != nil {
		return err
	}
	for i, sl := range slides {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := run.show(ctx, tab, &sl, 1); err != nil {
			return err
		}
		page, err := takeSnapshot(tab, sl, script, run)
		if err != nil {
			return err
		}
		// The size counted is the escaped one, which is what lands in the file.
		if err := write(deckFrame(sl, page)); err != nil {
			return err
		}
		run.Progress(0.95 * float64(i+1) / float64(len(slides)))
	}
	if err := write(deckViewerClose()); err != nil {
		return err
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return out.Close()
}
