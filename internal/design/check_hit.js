// Take one bounded snapshot before a click can open a menu over the other controls.
// Keep references, never retarget an action by index after a re-render.
(limit => {
  window.open = () => null;
  document.addEventListener('submit', event => event.preventDefault(), true);
  document.addEventListener('click', event => {
    const link = event.composedPath().find(el => el.matches?.('a[href]'));
    if (link && !link.getAttribute('href').startsWith('#')) event.preventDefault();
  }, true);

  const controls = 'button,[role="button"],[role="switch"],[role="tab"],[role="checkbox"],input[type="checkbox"],input[type="radio"],summary';
  const parent = el => el.assignedSlot || el.parentElement || el.getRootNode().host;
  const visible = el => {
    if (!el.isConnected || el.matches(':disabled') || getComputedStyle(el).visibility !== 'visible') return false;
    const r = el.getBoundingClientRect();
    if (r.width < 4 || r.height < 4 || r.right <= 0 || r.left >= innerWidth) return false;
    for (let p = el; p; p = parent(p)) {
      if (p.matches('[inert],[aria-disabled="true" i],[aria-hidden="true" i],[data-tk-library-bar]') || getComputedStyle(p).opacity === '0') return false;
    }
    return true;
  };

  // Even a payment button can be hit-tested. Only exercise local UI controls.
  const localButton = /^(next|back|open|close|show|hide|more|details|menu|click me|далее|назад|открыть|закрыть|показать|скрыть|ещё|подробнее|меню|жми)$/i;
  const risky = /pay|buy|order|book|send|submit|delete|remove|confirm|publish|save|checkout|purchase|charge|transfer|оплат|плат[её]ж|купить|заказ|брони|отправ|удал|подтверд|опублик|сохран|перевести/i;
  const safe = el => {
    for (let p = el; p; p = parent(p)) {
      if (p.matches('form,a[href],label,[download],[formaction],[form]')) return false;
    }
    if (el.matches('[type="submit"],[type="reset"]') || el.querySelector('a[href],input,button,[download]')) return false;
    const names = [el.textContent, el.getAttribute('aria-label'), el.getAttribute('title')].map(s => (s || '').trim()).filter(Boolean);
    const hints = [el.id, el.getAttribute('name'), el.getAttribute('data-action'), el.getAttribute('value'), el.getAttribute('onclick')];
    if (risky.test([...names, ...hints].join(' '))) return false;
    return el.matches('summary,[role="tab"],[role="switch"],[role="checkbox"],input[type="checkbox"],input[type="radio"]') ||
      (names.length > 0 && names.every(s => localButton.test(s)));
  };

  const point = el => {
    let r = el.getBoundingClientRect();
    if (r.top < 0 || r.bottom > innerHeight) {
      el.scrollIntoView({block: 'center', inline: 'nearest', behavior: 'instant'});
      r = el.getBoundingClientRect();
    }
    const x = (Math.max(0, r.left) + Math.min(innerWidth, r.right)) / 2;
    const y = (Math.max(0, r.top) + Math.min(innerHeight, r.bottom)) / 2;
    let hit = document.elementFromPoint(x, y);
    while (hit?.shadowRoot) {
      const child = hit.shadowRoot.elementFromPoint(x, y);
      if (!child || child === hit) break;
      hit = child;
    }
    for (let p = hit; p; p = parent(p)) {
      if (p === el) return {x, y};
      if (p.matches(controls + ',a[href],label,input')) break;
    }
    return null;
  };

  const nodes = [];
  const walk = root => {
    for (const el of root.querySelectorAll(controls)) {
      const r = el.getBoundingClientRect();
      if (r.bottom <= 0 || r.top > innerHeight * 3 || !visible(el)) continue;
      nodes.push(el);
      if (nodes.length === limit) return;
    }
    for (const host of root.querySelectorAll('*')) {
      if (host.shadowRoot) walk(host.shadowRoot);
      if (nodes.length === limit) return;
    }
  };
  walk(document);

  let target, received, panel, root;
  window.addEventListener('click', event => {
    if (!target || !event.isTrusted) return;
    if (event.composedPath().includes(target) && safe(target)) {
      received = true;
    } else {
      event.preventDefault();
      event.stopImmediatePropagation();
    }
  }, true);
  window.__tkCheck = {
    aim(i) {
      const el = nodes[i];
      if (!visible(el) || !safe(el)) return null;
      const pos = point(el);
      if (!pos) return null;
      target = el;
      received = false;
      root = el.getRootNode();
      panel = el.matches('[role="tab"]') && el.getAttribute('aria-controls');
      return pos;
    },
    finish() {
      target = null;
      if (!received) return 'missed';
      if (panel && !/\s/.test(panel)) {
        const tabPanel = root.getElementById(panel);
        if (!tabPanel || !visible(tabPanel)) return 'panel';
      }
      return 'ok';
    }
  };
  return nodes.map(el => ({
    label: (el.getAttribute('aria-label') || el.textContent.trim() || el.getAttribute('title') || el.tagName).replace(/\s+/g, ' ').trim().slice(0, 40),
    blocked: !point(el),
    safe: safe(el)
  }));
})
