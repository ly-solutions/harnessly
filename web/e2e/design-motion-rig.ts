// Offline harbour fixture shared by the pause and multi-video regressions.
import { readFileSync } from 'node:fs';
import type { Page } from '@playwright/test';

export const source = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8');
const host = `<!doctype html><meta charset="utf-8">
  <iframe name="first" width="370" height="330" src="/board"></iframe>
  <iframe name="second" width="370" height="330" src="/board"></iframe>
  <script>
    addEventListener('message', ({source, data}) => {
      if (data.type === 'tk:hand-key') source.postMessage({type:'tk:hand-end', save:data.key === 'Enter'}, location.origin);
      if (data.type === 'tk:hand-save') document.body.dataset.saved = data.html;
      if (data.type === 'tk:deck-select') document.body.dataset.selection = data.text;
    });
  </script>`;
const board = `<!doctype html><meta charset="utf-8">
  <script data-artifact="harbour" data-guest="1" src="/client.js"></script>
  <style>
    @keyframes drift { to { transform:translateX(40px) } }
    #light { animation: drift 4s linear infinite }
    #last { transform:translateX(12px) }
  </style>
  <div id="dc-root">
    <p id="caption" data-dc-tpl="1">Огни залива</p>
    <div id="light">Маяк</div><div id="boat">Катер</div><div id="still">Причал</div>
    <svg id="radar" width="72" height="22">
      <circle cx="10" cy="10" r="4"><animate attributeName="cx" values="10;60;10" dur="1s" repeatCount="indefinite"/></circle>
    </svg>
    <div id="first" data-motion="left" data-step="7" data-delay="2">Риф</div>
    <div id="last" data-motion="rise" data-step="240" data-delay="3">Берег</div>
  </div>
  <script>
    window.__dcRootName = () => 'Bay';
    window.__dcAnnotatedTemplate = () => '<p data-dc-tpl="1">Огни залива</p>';
    const wave = [{opacity:1}, {opacity:.25}];
    const sailing = document.querySelector('#boat').animate(wave,{duration:3000,iterations:Infinity});
    sailing.playbackRate = 1.5;
    const anchored = document.querySelector('#still').animate(wave,5000);
    anchored.pause();
    const d = document.body.dataset;
    const captionNode = document.querySelector('#caption').firstChild;
    d.edits = '';
    addEventListener('tk:anim-pause', e => {
      d.edits += e.detail.paused ? 'P' : 'R';
      if (!e.detail.paused) d.sameNode = String(document.querySelector('#caption').firstChild === captionNode);
    });
    let count = 0, frames = 0;
    setInterval(() => { d.tick = String(++count) }, 30);
    requestAnimationFrame(function tick() { d.frame = String(++frames); requestAnimationFrame(tick) });
  </script>`;

export async function previews(page: Page, locale: string) {
  const script = source(`../../internal/design/texts/client${locale}.js`)
    .replaceAll('{{hosts}}', '[]')
    .replaceAll('{{cli}}', 'example')
    .replaceAll('{{pages}}', 'ExamplePages')
    .replaceAll('{{args}}', 'ExampleArgs');
  await page.route('**/*', (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/client.js') return route.fulfill({ contentType: 'text/javascript', body: script });
    if (path === '/' || path === '/board') {
      return route.fulfill({ contentType: 'text/html', body: path === '/' ? host : board });
    }
    return route.abort();
  });
  await page.goto('https://motion.example.test/');
  return [page.frame('first')!, page.frame('second')!];
}

export const send = (page: Page, ...messages: Record<string, unknown>[]) =>
  page.evaluate((batch) => {
    for (const message of batch) window.frames[0].postMessage(message, location.origin);
  }, messages);
