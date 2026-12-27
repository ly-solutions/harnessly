(function () {
  'use strict';
  // The words a person reads are written here in English; the server puts their Russian (client.ru.json) in on a Russian
  // deployment.
  var TEXTS = {}/*texts*/;
  function T(text) { return TEXTS[text] || text; }
  var script = document.currentScript;
  var id = script && script.getAttribute('data-artifact');
  // A guest link's board (data-guest): the owner's tools — the live log, the live reload, the board bar, the state the agent reads — stay off; the bridge to the framing page stays.
  var guest = !!script && script.getAttribute('data-guest') === '1';
  // A headless check has no editor. Never publish its state as the board a person is seeing.
  if (window === window.top && location.pathname.indexOf('/m/check/__pv/') === 0) guest = true;
  var building = !!id && !guest && script.getAttribute('data-building') === '1';
  if (!id || (window.parent !== window.top && window.parent !== window)) return;

  // The speed of the page's animations, which the host sets for every board (`tk:anim-speed {rate}`): its CSS,
  // Web and SVG animations, and those a script draws by requestAnimationFrame and timers. This script stands ahead of the
  // page's own, so a library that keeps `performance.now` at its load keeps the slowed one. At full speed the frames and
  // the clock are the browser's. A video scene has a clock of its own (video-runtime.js), which is left alone.
  var setTimeout = window.setTimeout.bind(window), clearTimeout = window.clearTimeout.bind(window);
  var setInterval = window.setInterval.bind(window), clearInterval = window.clearInterval.bind(window);
  // The host's bridge, input and frame measurements keep real time while the board is held.
  var requestAnimationFrame = window.requestAnimationFrame.bind(window), cancelAnimationFrame = window.cancelAnimationFrame.bind(window);
  var realPerf = performance.now.bind(performance), realDate = Date.now.bind(Date);
  var holdMotion = function () {};
  var setAnimSpeed = (function () {
    if (script.getAttribute('data-video') === '1' || window.tkVideo) return function () {};
    var speed = 1, rate = 1, slowed = false, sweeping = false;
    var perfAt = 0, perfPage = 0, heldDate = 0;
    function pageTime(t) { return slowed ? perfPage + (t - perfAt) * rate : t; }
    performance.now = function () { return pageTime(realPerf()); };
    Date.now = function () {
      if (!rate) return heldDate;
      if (!slowed) return realDate();
      var t = realPerf();
      return Math.round(realDate() - (t - pageTime(t)));
    };
    // A callback already requested when the edit starts must wait too. Its original id stays cancellable
    // even after resuming and requesting another frame on its behalf.
    var deferred = new Map();
    window.requestAnimationFrame = function (callback) {
      if (typeof callback !== 'function') return requestAnimationFrame(callback);
      var id = requestAnimationFrame(function tick(t) {
        if (!rate) { deferred.set(id, { tick: tick, next: null }); return; }
        deferred.delete(id);
        callback.call(window, pageTime(Math.max(t, perfAt)));
      });
      return id;
    };
    window.cancelAnimationFrame = function (id) {
      var pending = deferred.get(Number(id));
      if (!pending) { cancelAnimationFrame(id); return; }
      deferred.delete(Number(id));
      if (pending.next !== null) cancelAnimationFrame(pending.next);
    };
    // A page's timer keeps the id it was given; a change of the speed starts it again for what is left of it.
    var timers = new Map();
    function start(timer) {
      if (!rate) {
        // Reserve a browser id for a timer created during the edit, without letting it run yet.
        if (!timer.id) { timer.id = setTimeout(function () {}, 0); clearTimeout(timer.id); }
        return;
      }
      timer.at = realPerf();
      timer.rate = rate;
      timer.now = setTimeout(function () { fire(timer); }, timer.left / rate);
      if (timer.id === 0) timer.id = timer.now;
    }
    function fire(timer) {
      if (timer.every) { timer.left = timer.wait; start(timer); } else timers.delete(timer.id);
      timer.callback.apply(window, timer.args);
    }
    function add(every) {
      var real = every ? setInterval : setTimeout;
      return function (callback, delay) {
        var wait = Number(delay);
        if (typeof callback !== 'function' || (!every && !(wait > 0))) return real.apply(null, arguments);
        if (!(wait > 0)) wait = 0;
        var timer = { id: 0, now: 0, callback: callback, args: Array.prototype.slice.call(arguments, 2), wait: wait, left: wait, every: every, at: 0, rate: 1 };
        start(timer);
        timers.set(timer.id, timer);
        return timer.id;
      };
    }
    function drop(id) {
      var timer = timers.get(Number(id));
      if (!timer) { clearTimeout(id); return; }
      timers.delete(timer.id);
      clearTimeout(timer.now);
    }
    window.setTimeout = add(false);
    window.setInterval = add(true);
    window.clearTimeout = drop;
    window.clearInterval = drop;
    // What the browser itself runs: each animation goes at its own speed times ours.
    var known = new WeakMap(), svgs = new Set(), frameAt = 0;
    function pace(doc) {
      (doc.getAnimations ? doc.getAnimations() : []).forEach(function (animation) {
        // One that follows the scroll has no speed.
        if (animation.timeline && animation.timeline !== doc.timeline) return;
        var mine = known.get(animation);
        if (!mine || animation.playbackRate !== mine.set) mine = { own: animation.playbackRate, set: 0 };
        mine.set = mine.own * rate;
        if (animation.playbackRate !== mine.set) animation.playbackRate = mine.set;
        mine.set = animation.playbackRate;
        known.set(animation, mine);
      });
    }
    function paceSvg(doc, passed) {
      doc.querySelectorAll('animate,animateTransform,animateMotion,set').forEach(function (el) {
        var svg = el.ownerSVGElement;
        while (svg && svg.ownerSVGElement) svg = svg.ownerSVGElement;
        if (svg && !svgs.has(svg) && !svg.animationsPaused()) { svg.pauseAnimations(); svgs.add(svg); }
      });
      svgs.forEach(function (svg) {
        if (svg.ownerDocument !== doc) return;
        if (!svg.isConnected) svgs.delete(svg); else if (rate && passed) svg.setCurrentTime(svg.getCurrentTime() + passed * rate / 1000);
      });
    }
    // The page and the frames of its own origin in it (a wrapper board's screen).
    function eachDoc(visit) {
      visit(document);
      document.querySelectorAll('iframe').forEach(function (frame) {
        try { if (frame.contentDocument) visit(frame.contentDocument); } catch (e) {}
      });
    }
    // During an edit the slide is still. Notice a newly painted element or a new CSS effect
    // without walking the whole document on every frame of a long pause.
    function wakeHeld() {
      if (!rate && !sweeping) { sweeping = true; requestAnimationFrame(sweep); }
    }
    var edits = window.MutationObserver && new MutationObserver(wakeHeld);
    document.addEventListener('animationstart', wakeHeld, true);
    document.addEventListener('transitionrun', wakeHeld, true);
    function sweep(t) {
      if (rate === 1) { sweeping = false; return; }
      var passed = frameAt ? Math.min(100, Math.max(0, t - frameAt)) : 0;
      frameAt = t;
      eachDoc(function (doc) { try { pace(doc); paceSvg(doc, passed); } catch (e) {} });
      if (rate) requestAnimationFrame(sweep); else sweeping = false;
    }
    function change(next) {
      if (next === rate) return;
      var t = realPerf();
      perfPage = pageTime(t);
      perfAt = t;
      slowed = true;
      if (rate) timers.forEach(function (timer) {
        clearTimeout(timer.now);
        timer.left = Math.max(0, timer.left - (t - timer.at) * timer.rate);
      });
      if (!next) heldDate = Math.round(realDate() - (t - perfPage));
      rate = next;
      frameAt = 0;
      if (rate) {
        timers.forEach(start);
        deferred.forEach(function (pending) {
          if (pending.next === null) pending.next = requestAnimationFrame(pending.tick);
        });
      }
      eachDoc(function (doc) { try { pace(doc); if (!rate) paceSvg(doc, 0); } catch (e) {} });
      if (rate === 1) {
        svgs.forEach(function (svg) { svg.unpauseAnimations(); });
        svgs.clear();
      } else if (!sweeping) { sweeping = true; requestAnimationFrame(sweep); }
    }
    holdMotion = function (held) {
      if (held === (rate === 0)) return;
      if (edits) {
        if (held) edits.observe(document, { subtree: true, childList: true, attributes: true, attributeFilter: ['class', 'style'] });
        else edits.disconnect();
      }
      change(held ? 0 : speed);
      window.dispatchEvent(new CustomEvent('tk:anim-pause', { detail: { paused: held, rate: speed } }));
    };
    return function (next) {
      if (typeof next !== 'number' || !(next >= 0.05 && next <= 1)) return;
      speed = next;
      if (rate) change(speed);
    };
  })();

  var errors = [];
  var onError = null;
  var onControl = function () {};
  // The live log an agent reads with `{{cli}} design logs`: a few dozen entries a page at most.
  var reported = 0;
  function report(kind, message) {
    if (guest || reported >= 40) return;
    reported += 1;
    var page = location.pathname.replace(/^\/a\/[^/]+\/p\//, '') + location.search;
    try { fetch('/__lib/log?a=' + encodeURIComponent(id) + '&k=' + kind + '&p=' + encodeURIComponent(page) + '&m=' + encodeURIComponent(String(message).slice(0, 600)), { cache: 'no-store', keepalive: true }).catch(function () {}); } catch (e) {}
  }
  window.addEventListener('error', function (event) {
    var error = event.error || {};
    var message = String(error.message || event.message || T('Script error'));
    errors.push({ message: message, stack: String(error.stack || '') });
    report('error', (error.stack || message) + (event.filename ? ' @ ' + event.filename + ':' + event.lineno : ''));
    if (onError) onError();
  });
  window.addEventListener('unhandledrejection', function (event) {
    var reason = event.reason || {};
    errors.push({ message: String(reason.message || reason), stack: String(reason.stack || '') });
    report('rejection', reason.stack || reason.message || reason);
    if (onError) onError();
  });
  try {
    new PerformanceObserver(function (list) {
      list.getEntries().forEach(function (entry) { if (entry.duration >= 200) report('longtask', T('Main thread busy ') + Math.round(entry.duration) + T(' ms')); });
    }).observe({ type: 'longtask', buffered: true });
  } catch (e) {}
  window.addEventListener('load', function () {
    setTimeout(function () {
      var nav = performance.getEntriesByType('navigation')[0];
      if (nav && nav.loadEventStart >= 3000) {
        var heavy = performance.getEntriesByType('resource').sort(function (a, b) { return b.duration - a.duration; }).slice(0, 3)
          .map(function (r) { return r.name.split('/').pop() + ' ' + Math.round(r.duration) + T(' ms'); }).join(', ');
        report('slow', T('Load ') + Math.round(nav.loadEventStart) + T(' ms; slowest: ') + heavy);
      }
    }, 0);
  });

  // The timeline of this design, for the agent to read later with `{{cli}} design timeline` and `{{cli}} design moment`:
  // what the owner did and what the page suffered, each event with its time. Nothing here reads what a person types, and
  // nothing runs for a guest. It must not cost frames: every listener is passive, bursts are throttled, events wait in
  // a queue and leave in small batches when the browser is idle, and the volume of one page load is capped.
  var noteTweak = function () {};
  if (!guest) (function () {
    var FLUSH_MS = 2000, BATCH_EVENTS = 20, URL_CHARS = 5200, MAX_EVENTS = 3000, QUEUE_MAX = 200;
    var SCROLL_MS = 250, RESIZE_MS = 300, SLOW_REQUEST_MS = 1500, JANK_GAP_MS = 50, JANK_MAX = 300, ACTIVE_TAIL_MS = 700;
    var queue = [], taken = 0, flushTimer = 0;
    function pageName() { return location.pathname.replace(/^\/a\/[^/]+\/p\//, '') + location.search; }
    function clip(value, max) { value = String(value == null ? '' : value).replace(/\s+/g, ' ').trim(); return value.length > max ? value.slice(0, max) : value; }
    function note(kind, fields, at) {
      if (taken >= MAX_EVENTS) return;
      taken += 1;
      var event = fields || {};
      event.k = kind;
      event.t = Math.round(at || realDate());
      queue.push(event);
      if (queue.length > QUEUE_MAX) queue.splice(0, queue.length - QUEUE_MAX);
      if (queue.length >= BATCH_EVENTS) later(0, true); else later(FLUSH_MS, false);
    }
    // A full batch does not wait for the slow timer that an earlier event set.
    function later(ms, urgent) {
      if (flushTimer && !urgent) return;
      clearTimeout(flushTimer);
      flushTimer = setTimeout(function () {
        flushTimer = 0;
        if (window.requestIdleCallback) requestIdleCallback(function () { flush(); }, { timeout: 1000 }); else flush();
      }, ms);
    }
    // The batch rides a GET like the log line does; the part that does not fit the address waits for the next request.
    function flush() {
      var page = encodeURIComponent(pageName());
      while (queue.length) {
        var count = 0, text = '[';
        while (count < queue.length && count < BATCH_EVENTS * 2) {
          var piece = JSON.stringify(queue[count]);
          if (count && encodeURIComponent(text + ',' + piece).length > URL_CHARS) break;
          text += (count ? ',' : '') + piece;
          count += 1;
        }
        queue.splice(0, count);
        try { fetch('/__lib/log?a=' + encodeURIComponent(id) + '&p=' + page + '&e=' + encodeURIComponent(text + ']'), { cache: 'no-store', keepalive: true }).catch(function () {}); } catch (e) {}
      }
    }

    // Where an element is, as a short selector: its tag, id and first classes, with up to two parents.
    function describe(node) {
      var parts = [];
      for (var depth = 0; node && node.nodeType === 1 && depth < 3; depth += 1, node = node.parentElement) {
        var part = node.tagName.toLowerCase();
        if (node.id) part += '#' + clip(node.id, 30);
        else if (typeof node.className === 'string' && node.className.trim()) part += '.' + node.className.trim().split(/\s+/).slice(0, 2).map(function (name) { return clip(name, 30); }).join('.');
        parts.unshift(part);
        if (node.id) break;
      }
      return parts.join(' > ');
    }
    // What a person would call the element. The value of a field is never read: a field is named by its label only.
    function label(node) {
      var tag = node.tagName.toLowerCase();
      if (tag === 'input' || tag === 'textarea' || tag === 'select') return clip(node.getAttribute('aria-label') || node.getAttribute('placeholder') || node.name || node.type, 80);
      if (node.isContentEditable) return clip(node.getAttribute('aria-label'), 80);
      return clip(node.getAttribute('aria-label') || node.textContent, 80);
    }

    // Navigation and the viewport.
    function navigated() { note('nav', { u: pageName(), w: innerWidth, h: innerHeight, dpr: window.devicePixelRatio || 1 }); }
    navigated();
    window.addEventListener('popstate', navigated, { passive: true });
    window.addEventListener('hashchange', navigated, { passive: true });
    ['pushState', 'replaceState'].forEach(function (name) {
      var original = history[name];
      if (typeof original !== 'function') return;
      history[name] = function () {
        var result = original.apply(this, arguments);
        try { navigated(); } catch (e) {}
        return result;
      };
    });
    var resizeTimer = 0;
    window.addEventListener('resize', function () {
      clearTimeout(resizeTimer);
      resizeTimer = setTimeout(function () { note('vp', { w: innerWidth, h: innerHeight, dpr: window.devicePixelRatio || 1 }); }, RESIZE_MS);
    }, { passive: true });

    // Clicks and taps, and scrolling (the last position of a burst).
    document.addEventListener('click', function (event) {
      var target = event.target;
      if (!target || target.nodeType !== 1) return;
      var node = target.closest ? (target.closest('a,button,input,select,textarea,label,summary,[role="button"],[role="tab"],[role="link"],[onclick]') || target) : target;
      note('click', { tag: node.tagName.toLowerCase(), sel: describe(node), tx: label(node), x: Math.round(event.clientX), y: Math.round(event.clientY) });
    }, { capture: true, passive: true });
    var scrollTimer = 0, scrollTarget = null;
    document.addEventListener('scroll', function (event) {
      scrollTarget = event.target;
      if (scrollTimer) return;
      scrollTimer = setTimeout(function () {
        scrollTimer = 0;
        var node = scrollTarget;
        if (!node || node === document || node === document.documentElement || node === document.body) {
          var root = document.scrollingElement || document.documentElement;
          note('scroll', { y: Math.round(root.scrollTop), max: Math.max(0, Math.round(root.scrollHeight - innerHeight)) });
        } else if (node.nodeType === 1) {
          note('scroll', { sel: describe(node), y: Math.round(node.scrollTop), max: Math.max(0, Math.round(node.scrollHeight - node.clientHeight)) });
        }
      }, SCROLL_MS);
    }, { capture: true, passive: true });

    // Tweak changes are noted where the board script applies them (setControl calls noteTweak).
    noteTweak = function (name, value) { note('tweak', { n: clip(name, 40), v: clip(value, 60) }); };

    // The console: errors and warnings only, with the first arguments as text.
    ['error', 'warn'].forEach(function (level) {
      var original = console[level];
      if (typeof original !== 'function') return;
      console[level] = function () {
        try {
          note('console', { l: level, m: clip(Array.prototype.slice.call(arguments, 0, 4).map(function (arg) {
            if (arg && arg.stack) return arg.stack;
            if (arg && typeof arg === 'object') { try { return JSON.stringify(arg); } catch (e) { return String(arg); } }
            return String(arg);
          }).join(' '), 400) });
        } catch (e) {}
        return original.apply(this, arguments);
      };
    });
    window.addEventListener('error', function (event) {
      var target = event.target;
      if (target && target !== window && target.nodeType === 1) {
        // A picture, script or style that did not load: the error event of an element does not bubble, so it is caught on the way down.
        var source = target.currentSrc || target.src || target.href;
        if (source) note('req', { me: 'GET', u: requestName(source), st: 0, d: 0, x: target.tagName.toLowerCase() });
        return;
      }
      note('err', { l: 'error', m: clip(event.message || (event.error && event.error.message) || 'Script error', 300) });
    }, true);
    window.addEventListener('unhandledrejection', function (event) {
      var reason = event.reason || {};
      note('err', { l: 'rejection', m: clip(reason.message || reason, 300) });
    }, { passive: true });

    // Requests: those that failed or took long. The address loses its query (it may hold tokens).
    function requestName(address) {
      try {
        var u = new URL(address, location.href);
        return clip((u.origin === location.origin ? '' : u.origin) + u.pathname, 120);
      } catch (e) { return clip(address, 120); }
    }
    function ours(address) { return String(address).indexOf('/__lib/') >= 0; }
    if (typeof window.fetch === 'function') {
      var nativeFetch = window.fetch;
      window.fetch = function (input, init) {
        var address = input && input.url || input;
        var method = (init && init.method || input && input.method || 'GET').toUpperCase();
        if (ours(address)) return nativeFetch.apply(this, arguments);
        var began = realPerf();
        var result = nativeFetch.apply(this, arguments);
        result.then(function (response) {
          var took = realPerf() - began;
          if (!response.ok || took >= SLOW_REQUEST_MS) note('req', { me: method, u: requestName(address), st: response.status, d: Math.round(took), x: 'fetch' });
        }, function () {
          note('req', { me: method, u: requestName(address), st: 0, d: Math.round(realPerf() - began), x: 'fetch' });
        });
        return result;
      };
    }
    if (window.XMLHttpRequest) {
      var nativeOpen = XMLHttpRequest.prototype.open;
      XMLHttpRequest.prototype.open = function (method, address) {
        var request = this, began = 0;
        if (!ours(address)) {
          request.addEventListener('loadstart', function () { began = realPerf(); });
          request.addEventListener('loadend', function () {
            var took = realPerf() - began;
            if (request.status === 0 || request.status >= 400 || took >= SLOW_REQUEST_MS) note('req', { me: String(method).toUpperCase(), u: requestName(address), st: request.status, d: Math.round(took), x: 'xhr' });
          });
        }
        return nativeOpen.apply(this, arguments);
      };
    }

    // Long tasks, slow input, layout shifts and the vitals, from the browser's own observers.
    function observe(type, handler, extra) {
      try {
        var options = { type: type, buffered: true };
        for (var key in extra || {}) options[key] = extra[key];
        new PerformanceObserver(function (list) { list.getEntries().forEach(handler); }).observe(options);
      } catch (e) {}
    }
    function wall(entry) { return performance.timeOrigin + entry.startTime; }
    observe('longtask', function (entry) { note('lt', { d: Math.round(entry.duration) }, wall(entry)); });
    observe('resource', function (entry) {
      if (entry.initiatorType === 'fetch' || entry.initiatorType === 'xmlhttprequest' || ours(entry.name)) return;
      var failed = typeof entry.responseStatus === 'number' && entry.responseStatus >= 400;
      if (failed || entry.duration >= SLOW_REQUEST_MS) note('req', { me: 'GET', u: requestName(entry.name), st: entry.responseStatus || 200, d: Math.round(entry.duration), x: entry.initiatorType }, wall(entry));
    });
    var lcp = 0, cls = 0, worstInput = 0;
    observe('largest-contentful-paint', function (entry) { lcp = entry.startTime; });
    observe('layout-shift', function (entry) {
      if (entry.hadRecentInput) return;
      cls += entry.value;
      if (entry.value >= 0.1) {
        var source = entry.sources && entry.sources[0] && entry.sources[0].node;
        note('shift', { v: Math.round(entry.value * 1000) / 1000, sel: source && source.nodeType === 1 ? describe(source) : '' }, wall(entry));
      }
    });
    observe('event', function (entry) {
      if (!entry.interactionId) return;
      if (entry.duration > worstInput) worstInput = entry.duration;
      if (entry.duration >= 200) note('inp', { n: entry.name, d: Math.round(entry.duration), sel: entry.target && entry.target.nodeType === 1 ? describe(entry.target) : '' }, wall(entry));
    }, { durationThreshold: 40 });
    var vitalsSent = false;
    function sendVitals() {
      if (vitalsSent) return;
      vitalsSent = true;
      if (lcp) note('vital', { n: 'LCP', v: Math.round(lcp) });
      note('vital', { n: 'CLS', v: Math.round(cls * 1000) / 1000 });
      if (worstInput) note('vital', { n: 'INP', v: Math.round(worstInput) });
    }

    // Dropped frames. A frame loop runs only while something moves: after a scroll, a pointer or key event, a resize,
    // a transition or an animation, and stops 0.7 s after the last of them and when no animation is running.
    var loopOn = false, lastActive = 0, lastFrame = 0, burst = null, jankCount = 0, nextProbe = 0;
    function endBurst(now) {
      if (burst && now - burst.began >= 400 && burst.frames > 4) {
        var fps = burst.frames / ((now - burst.began) / 1000);
        if (burst.janky > 0 || fps < 50) note('fps', { d: Math.round(now - burst.began), f: Math.round(fps), j: burst.janky, w: Math.round(burst.worst) });
      }
      burst = null;
    }
    function frame(now) {
      if (document.hidden) { lastFrame = 0; burst = null; loopOn = false; return; }
      if (lastFrame) {
        var gap = now - lastFrame;
        if (!burst) burst = { began: lastFrame, frames: 0, janky: 0, worst: 0 };
        burst.frames += 1;
        if (gap > JANK_GAP_MS) {
          burst.janky += 1;
          if (gap > burst.worst) burst.worst = gap;
          if (jankCount < JANK_MAX) { jankCount += 1; note('jank', { d: Math.round(gap), n: Math.max(1, Math.round(gap / 16.7) - 1) }); }
        }
      }
      lastFrame = now;
      if (now - lastActive < ACTIVE_TAIL_MS || now < nextProbe) { requestAnimationFrame(frame); return; }
      // A filled entrance or a paused carousel can stay in getAnimations indefinitely. Avoid a style
      // flush on every frame of a long-running loop, and stop sampling when nothing advances.
      nextProbe = now + 250;
      try {
        if (document.getAnimations && document.getAnimations().some(function (a) {
          return a.playState === 'running' && a.playbackRate !== 0;
        })) { requestAnimationFrame(frame); return; }
      } catch (e) {}
      endBurst(now);
      lastFrame = 0;
      loopOn = false;
    }
    function active() {
      lastActive = realPerf();
      if (loopOn) return;
      loopOn = true;
      lastFrame = 0;
      requestAnimationFrame(frame);
    }
    ['scroll', 'pointerdown', 'pointermove', 'keydown', 'wheel', 'touchmove', 'resize', 'transitionstart', 'animationstart'].forEach(function (name) {
      var last = 0;
      // A busy stream of moves wakes the loop at most every 100 ms.
      document.addEventListener(name, function () { var t = realPerf(); if (t - last > 100) { last = t; active(); } }, { capture: true, passive: true });
    });

    // The queue leaves when the page is hidden or closed, and the vitals with it.
    document.addEventListener('visibilitychange', function () { if (document.visibilityState === 'hidden') { sendVitals(); flush(); } }, { passive: true });
    window.addEventListener('pagehide', function () { sendVitals(); flush(); }, { passive: true });
  })();

  var current = null;
  var scrollKey = function () { return 'tk-lib-scroll:' + location.pathname + location.search; };
  try {
    var saved = sessionStorage.getItem(scrollKey());
    if (saved) {
      sessionStorage.removeItem(scrollKey());
      window.addEventListener('load', function () { window.scrollTo(0, Number(saved) || 0); });
    }
  } catch (e) {}
  // A change is applied in place, the way Claude Design streams edits into an open board: the board's own
  // template and logic go to the runtime (__dcUpdate), a stylesheet is swapped, a page script of a wrapper board is
  // run again and the page drawn anew. Only what cannot be applied reloads the page. Changes come as a stream;
  // a slow poll catches what a stream that a proxy holds back would miss.
  var PREFIX = '/a/' + encodeURIComponent(id) + '/p/';
  function projectPath(href) {
    try {
      var u = new URL(href, location.href);
      if (u.origin !== location.origin || u.pathname.indexOf(PREFIX) !== 0) return null;
      return decodeURIComponent(u.pathname.slice(PREFIX.length));
    } catch (e) { return null; }
  }
  function loadedFiles() {
    var seen = {};
    performance.getEntriesByType('resource').forEach(function (entry) { var file = projectPath(entry.name); if (file) seen[file] = true; });
    document.querySelectorAll('link[rel="stylesheet"][href],script[src]').forEach(function (node) { var file = projectPath(node.href || node.src); if (file) seen[file] = true; });
    return seen;
  }
  function boardParts(text) {
    var open = /<x-dc(?:\s[^>]*)?>/.exec(text);
    var close = text.lastIndexOf('</x-dc>');
    if (!open || close < open.index) return null;
    var script = new DOMParser().parseFromString(text, 'text/html').querySelector('script[data-dc-script]');
    return {
      outside: text.slice(0, open.index) + text.slice(close),
      template: text.slice(open.index + open[0].length, close),
      js: script ? script.textContent : '',
      props: script ? script.getAttribute('data-props') : null
    };
  }
  var lastBoard = null;
  // A hand edit changed the markup the engine owns: its next change loads the board whole.
  var handStale = false;
  function fetchBoard() {
    return fetch(location.pathname + location.search, { cache: 'no-store' }).then(function (response) {
      if (!response.ok) throw new Error('HTTP ' + response.status);
      return response.text();
    }).then(boardParts);
  }
  function isDesignBoard() { return typeof window.__dcUpdate === 'function' && typeof window.__dcRootName === 'function'; }
  window.addEventListener('load', function () {
    setTimeout(function () { if (isDesignBoard()) fetchBoard().then(function (parts) { lastBoard = parts; }, function () {}); }, 300);
  });
  function refreshBoard() {
    if (!isDesignBoard()) return Promise.resolve(false);
    return fetchBoard().then(function (next) {
      var prev = lastBoard;
      if (building || !next || !prev || prev.outside !== next.outside) return false;
      var name = window.__dcRootName();
      if (prev.props !== next.props && next.props !== null) window.__dcUpdate(name, 'props', next.props, false);
      if (prev.js !== next.js) window.__dcUpdate(name, 'js', next.js, false);
      if (prev.template !== next.template || prev.js !== next.js) window.__dcUpdate(name, 'html', next.template, false);
      var dcRoot = document.getElementById('dc-root');
      if (dcRoot && dcRoot.childNodes.length === 0) return false;
      lastBoard = next;
      return true;
    });
  }
  function swapStyles(file) {
    var swapped = false;
    document.querySelectorAll('link[rel="stylesheet"][href]').forEach(function (link) {
      if (projectPath(link.href) !== file) return;
      var url = new URL(link.href);
      url.searchParams.set('tkh', String(realDate()));
      var fresh = link.cloneNode();
      fresh.href = url.href;
      fresh.addEventListener('load', function () { link.remove(); });
      fresh.addEventListener('error', function () { fresh.remove(); });
      link.after(fresh);
      swapped = true;
    });
    return swapped;
  }
  function rerunScripts(files) {
    return files.reduce(function (chain, file) {
      return chain.then(function () {
        return new Promise(function (resolve, reject) {
          var old = null;
          document.querySelectorAll('script[src]').forEach(function (node) { if (projectPath(node.src) === file) old = node; });
          if (!old) { reject(new Error('no script')); return; }
          var url = new URL(old.src);
          url.searchParams.set('tkh', String(realDate()));
          var fresh = document.createElement('script');
          fresh.src = url.href;
          fresh.onload = function () { old.remove(); resolve(); };
          fresh.onerror = function () { fresh.remove(); reject(new Error('script failed')); };
          old.after(fresh);
        });
      });
    }, Promise.resolve());
  }
  // A board in a slot by path is a sandbox with an opaque origin, and its own reload is a cross-site navigation: a proxy in
  // front of the platform (Teleport) does not let it through and answers with its sign-in page, which may not be framed,
  // and Chrome draws a broken frame instead of the board. The framing page reloads the frame itself, from its
  // own origin; until then the board stays as it was. Only when no host answers does the board reload on its own.
  var HOST_RELOAD_WAIT = 1500;
  var reloading = false;
  function hardReload() {
    try { sessionStorage.setItem(scrollKey(), String(window.scrollY)); } catch (e) {}
    if (reloading) return;
    reloading = true;
    // location.origin names the address even in a sandbox; window.origin is the one that says «null» there. A host that
    // draws the settings reloads its frame under its own loader, so no white page is seen.
    if (window.parent !== window && (window.origin === 'null' || hosted)) {
      try { window.parent.postMessage({ type: 'tk:reload' }, '*'); } catch (e) {}
      setTimeout(function () { location.reload(); }, HOST_RELOAD_WAIT);
      return;
    }
    location.reload();
  }
  var applied = function () {};
  function apply(paths) {
    if (!paths.length) return;
    var seen = loadedFiles();
    var me = projectPath(location.href);
    var styles = [];
    var scripts = [];
    var boardChanged = false;
    var reload = false;
    paths.forEach(function (file) {
      if (file === me) boardChanged = true;
      else if (!seen[file]) return;
      else if (/\.css$/i.test(file)) styles.push(file);
      else if (/\.m?js$/i.test(file) && window.{{pages}} && document.getElementById('root')) scripts.push(file);
      else reload = true;
    });
    if (reload || (boardChanged && (handStale || !isDesignBoard()))) { hardReload(); return; }
    if (!boardChanged && !styles.length && !scripts.length) return;
    for (var i = 0; i < styles.length; i += 1) if (!swapStyles(styles[i])) { hardReload(); return; }
    errors = [];
    var chain = Promise.resolve(true);
    if (scripts.length) chain = chain.then(function () { return rerunScripts(scripts); }).then(function () { return drawInPlace(location.href); });
    if (boardChanged) chain = chain.then(function (ok) { return ok && refreshBoard(); });
    chain.then(function (ok) {
      if (ok === false) { hardReload(); return; }
      applied();
      setTimeout(showError, 0);
    }, hardReload);
  }
  function readVersion() {
    return fetch('/__lib/version?a=' + encodeURIComponent(id), { cache: 'no-store' })
      .then(function (response) { return response.ok ? response.json() : null; })
      .then(function (data) { return data && typeof data.version === 'number' ? data.version : null; });
  }
  function catchUp() {
    if (current === null) return readVersion().then(function (version) { current = version; });
    var since = current;
    return readVersion().then(function (version) {
      if (version === null || version === since) return;
      current = version;
      return fetch('/__lib/changes?a=' + encodeURIComponent(id) + '&since=' + since, { cache: 'no-store' })
        .then(function (response) { return response.ok ? response.json() : { paths: [] }; })
        .then(function (data) { apply(data.paths || []); });
    });
  }
  var streaming = false;
  // A deck's board out of sight (the host's tk:deck-live): no stream and no polling. A deck keeps all its slides loaded,
  // and a browser opens six connections to a host over HTTP/1.1: a stream per slide would take them all and stall every
  // other load. On screen again the board catches up and listens.
  var quiet = false;
  var onQuiet = function () {};
  var stream = null;
  var streamDead = false;
  function poll() {
    var idle = document.hidden || quiet;
    var wait = streaming ? 5000 : 1000;
    if (idle) wait = 3000;
    setTimeout(function () { (idle ? Promise.resolve() : catchUp()).then(poll, poll); }, wait);
  }
  function setQuiet(on) {
    if (guest || on === quiet) return;
    quiet = on;
    onQuiet();
    if (on) {
      if (stream) { stream.close(); stream = null; }
      streaming = false;
      return;
    }
    catchUp().then(function () {}, function () {});
    listen();
  }
  function controlAddress() {
    var chat = new URLSearchParams(location.search).get('__tkChat');
    return chat ? '&chat=' + encodeURIComponent(chat) + '&board=' + encodeURIComponent(projectPath(location.href) || '') : '';
  }
  function listen() {
    if (!window.EventSource || stream || streamDead || quiet) return;
    var source = new EventSource('/__lib/events?a=' + encodeURIComponent(id) + controlAddress());
    stream = source;
    var failures = 0;
    source.onopen = function () { streaming = true; failures = 0; };
    source.onmessage = function (event) {
      var data = null;
      try { data = JSON.parse(event.data); } catch (e) { return; }
      apply(data && data.paths || []);
      readVersion().then(function (version) { if (version !== null) current = version; }, function () {});
    };
    source.addEventListener('control', function (event) {
      try { onControl(JSON.parse(event.data)); } catch (e) {}
    });
    source.addEventListener('unwatchable', function () { streaming = false; });
    source.onerror = function () {
      streaming = false;
      failures += 1;
      if (failures < 3) return;
      source.close();
      streamDead = true;
      if (stream === source) stream = null;
    };
  }
  if (!guest) {
    catchUp().then(poll, poll);
    listen();
  }

  var LABELS = {
    Desktop: T('Screen'), Mobile: T('Screen'), Empty: T('Empty'), Loading: T('Loading'), ErrorState: T('Error'), History: T('History'), Blank: T('Blank'),
    Description: T('Description'), Cover: T('Cover'), Venue: T('Venue'), SalesSettings: T('Sales'), PageContent: T('Page'), Media: T('Media'),
    EventLinks: T('Links'), Waves: T('Waves'), PromoCodes: T('Promo codes'), Blocks: T('Blocks'), BlocksLoading: T('Blocks · loading'),
    Highlights: T('Highlights'), HighlightsEmpty: T('Highlights · empty'), HighlightsLoading: T('Highlights · loading'), HighlightsError: T('Highlights · error'),
    Albums: T('Albums'), AlbumsEmpty: T('Albums · empty')
  };
  var ICONS = {"search":"<svg viewBox=\"0 0 24 24\"><circle cx=\"11\" cy=\"11\" r=\"7\"/><path d=\"M20 20l-3.5-3.5\"/></svg>","check":"<svg viewBox=\"0 0 24 24\"><path d=\"M5 12.5l4.5 4.5L19 7\"/></svg>","desktop":"<svg viewBox=\"0 0 24 24\"><rect x=\"3\" y=\"4\" width=\"18\" height=\"12\" rx=\"2\"/><path d=\"M8 20h8M12 16v4\"/></svg>","phone":"<svg viewBox=\"0 0 24 24\"><rect x=\"7\" y=\"2.5\" width=\"10\" height=\"19\" rx=\"2.5\"/><path d=\"M11 18.5h2\"/></svg>","prev":"<svg viewBox=\"0 0 24 24\"><path d=\"M15 18l-6-6 6-6\"/></svg>","next":"<svg viewBox=\"0 0 24 24\"><path d=\"M9 18l6-6-6-6\"/></svg>","down":"<svg viewBox=\"0 0 24 24\"><path d=\"M6 9l6 6 6-6\"/></svg>","sun":"<svg viewBox=\"0 0 24 24\"><circle cx=\"12\" cy=\"12\" r=\"4\"/><path d=\"M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4\"/></svg>","moon":"<svg viewBox=\"0 0 24 24\"><path d=\"M20 14.5A8 8 0 019.5 4a8 8 0 1010.5 10.5z\"/></svg>","hide":"<svg viewBox=\"0 0 24 24\"><path d=\"M5 12h14\"/></svg>","close":"<svg viewBox=\"0 0 24 24\"><path d=\"M6 6l12 12M18 6L6 18\"/></svg>","sliders":"<svg viewBox=\"0 0 24 24\"><path d=\"M4 6h10M18 6h2M4 12h4M12 12h8M4 18h12M20 18h0\"/><circle cx=\"16\" cy=\"6\" r=\"2\"/><circle cx=\"10\" cy=\"12\" r=\"2\"/><circle cx=\"18\" cy=\"18\" r=\"2\"/></svg>","boards":"<svg viewBox=\"0 0 24 24\"><rect x=\"3\" y=\"3\" width=\"7\" height=\"7\" rx=\"1.5\"/><rect x=\"14\" y=\"3\" width=\"7\" height=\"7\" rx=\"1.5\"/><rect x=\"3\" y=\"14\" width=\"7\" height=\"7\" rx=\"1.5\"/><rect x=\"14\" y=\"14\" width=\"7\" height=\"7\" rx=\"1.5\"/></svg>"};
  var COLLAPSED = 'tk-lib-bar-collapsed';
  function label(variant) { return LABELS[variant] || variant; }
  function make(tag, attrs, text) {
    var node = document.createElement(tag);
    for (var name in attrs) node.setAttribute(name, attrs[name]);
    if (text) node.textContent = text;
    return node;
  }
  function iconButton(icon, title) {
    var button = make('button', { type: 'button', class: 'icon', 'aria-label': title, title: title });
    button.innerHTML = ICONS[icon];
    return button;
  }
  function here() { return new URL(location.href); }
  function isBoard(href) {
    var board = new URL(href, location.origin);
    var now = here();
    if (board.pathname !== now.pathname) return false;
    var page = board.searchParams.get('id');
    return page === null || (page === now.searchParams.get('id') && (board.searchParams.get('m') || '') === (now.searchParams.get('m') || ''));
  }
  function carryTheme(href) {
    var target = new URL(href, location.origin);
    var theme = here().searchParams.get('theme');
    if (theme && target.searchParams.has('theme')) target.searchParams.set('theme', theme);
    return target.pathname + target.search;
  }
  function withParam(name, value) {
    var now = here();
    now.searchParams.set(name, value);
    return now.pathname + now.search;
  }
  function stored(key) { try { return localStorage.getItem(key); } catch (e) { return null; } }
  function store(key, value) { try { if (value) localStorage.setItem(key, value); else localStorage.removeItem(key); } catch (e) {} }

  /** A page of a wrapper board is drawn by {{pages}}: another board of the same kind is drawn in place. */
  function drawInPlace(href) {
    var target = new URL(href, location.origin);
    var page = target.searchParams.get('id');
    var root = document.getElementById('root');
    if (!page || !root || target.pathname !== location.pathname || !window.{{pages}} || typeof window.{{pages}}.render !== 'function') return false;
    var fresh = document.createElement('div');
    fresh.id = 'root';
    root.replaceWith(fresh);
    window.{{args}} = target.searchParams.get('m') === '1' ? { viewport: 'mobile' } : undefined;
    var dark = (target.searchParams.get('theme') || 'dark') === 'dark';
    document.documentElement.classList.toggle('dark', dark);
    if (dark) document.documentElement.dataset.theme = 'dark'; else delete document.documentElement.dataset.theme;
    errors = [];
    try {
      window.{{pages}}.render(page, target.searchParams.get('v') || 'Desktop', fresh);
    } catch (error) {
      errors.push({ message: String(error && error.message || error), stack: String(error && error.stack || '') });
    }
    window.scrollTo(0, 0);
    return true;
  }

  var host = make('div', { 'data-tk-library-bar': '' });
  var root = host.attachShadow({ mode: 'open' });
  var style = make('style');
  style.textContent = ":host([data-hosted]) .bar,:host([data-hosted]) .pill{display:none}:host{all:initial;position:fixed;left:0;right:0;bottom:14px;z-index:2147483646;display:flex;justify-content:center;pointer-events:none;font:500 12.5px/1 system-ui,-apple-system,\"Segoe UI\",Roboto,sans-serif;color-scheme:dark;-webkit-font-smoothing:antialiased}.bar,.pill{pointer-events:auto;display:flex;align-items:center;gap:2px;height:36px;max-width:calc(100vw - 24px);padding:0 4px;box-sizing:border-box;border-radius:10px;background:rgba(24,24,30,.9);color:#e9e9ee;border:1px solid rgba(255,255,255,.1);box-shadow:0 8px 28px rgba(0,0,0,.38);backdrop-filter:blur(10px) saturate(1.4)}.pill{position:fixed;right:14px;bottom:14px;width:36px;padding:0;justify-content:center}button{all:unset;box-sizing:border-box;display:inline-flex;align-items:center;justify-content:center;gap:6px;height:28px;min-width:28px;padding:0 8px;border-radius:7px;cursor:pointer;color:inherit;white-space:nowrap}button.icon{padding:0}button:hover{background:rgba(255,255,255,.09)}button:focus-visible,input:focus-visible{outline:2px solid #a08bff;outline-offset:1px}button[aria-current=\"true\"]{background:rgba(160,139,255,.22);color:#fff}svg{width:16px;height:16px;flex:none;stroke:currentColor;fill:none;stroke-width:1.8;stroke-linecap:round;stroke-linejoin:round}button[aria-pressed=\"true\"]{background:rgba(160,139,255,.22);color:#fff}.toast{position:fixed;top:12px;left:50%;transform:translateX(-50%);padding:6px 12px;border-radius:999px;background:rgba(24,24,30,.9);color:#e9e9ee;border:1px solid rgba(255,255,255,.1);font-size:12px;pointer-events:none}.toast[hidden],.tweaks[hidden]{display:none}.tweaks{pointer-events:auto;position:fixed;width:300px;max-width:calc(100vw - 16px);max-height:calc(100vh - 80px);display:flex;flex-direction:column;border-radius:14px;background:rgba(24,24,30,.96);color:#e9e9ee;border:1px solid rgba(255,255,255,.1);box-shadow:0 16px 44px rgba(0,0,0,.5);backdrop-filter:blur(12px) saturate(1.4);font-weight:400}.tweaks-head{display:flex;align-items:center;gap:2px;height:40px;padding:0 6px 0 14px;cursor:grab;user-select:none;touch-action:none;border-bottom:1px solid rgba(255,255,255,.07)}.tweaks[data-folded] .tweaks-head{border-bottom:0}.tweaks-title{flex:1;font-weight:600;font-size:13px}.tweaks-body{overflow:auto;padding:6px 14px 14px;display:flex;flex-direction:column;gap:14px}.section h3{margin:8px 0 8px;font-size:11px;font-weight:600;letter-spacing:.06em;text-transform:uppercase;color:#8e8e9a}.control{display:flex;flex-direction:column;gap:6px;margin-bottom:10px}.control-label{font-size:12px;color:#b6b6c0}.chips{display:flex;flex-wrap:wrap;gap:4px}.chips button{height:28px;padding:0 10px;background:rgba(255,255,255,.06);font-size:12px}.chips button[aria-pressed=\"true\"]{background:rgba(160,139,255,.3);color:#fff}.switch{width:36px;min-width:36px;height:20px;padding:0;border-radius:999px;background:rgba(255,255,255,.16);position:relative}.switch::after{content:\"\";position:absolute;left:3px;top:3px;width:14px;height:14px;border-radius:50%;background:#fff;transition:transform .15s}.switch[aria-checked=\"true\"]{background:#7c5cff}.switch[aria-checked=\"true\"]::after{transform:translateX(16px)}.tweaks input{height:30px}.finder{width:min(380px,calc(100vw - 24px));max-height:min(64vh,520px);padding:0;gap:0;bottom:48px;overflow:hidden;border-radius:14px;background:rgba(22,22,28,.97);box-shadow:0 0 0 .5px rgba(255,255,255,.04),0 18px 48px rgba(0,0,0,.5),0 4px 12px rgba(0,0,0,.25);opacity:0;pointer-events:none;transform:translateX(-50%) translateY(6px) scale(.97);transform-origin:50% 100%;transition:opacity .14s ease,transform .14s cubic-bezier(.16,1,.3,1)}.finder[data-open]{opacity:1;pointer-events:auto;transform:translateX(-50%) scale(1)}.finder .search{position:relative;flex:none;padding:8px 8px 4px}.finder .search svg{position:absolute;left:19px;top:17px;width:16px;height:16px;color:#7f7f8e;pointer-events:none}.finder input{height:34px;padding:0 10px 0 32px;border-radius:9px;background:rgba(255,255,255,.04);border:1px solid rgba(255,255,255,.08);font-size:13px;transition:border-color .12s,box-shadow .12s,background .12s}.finder input::placeholder{color:#7f7f8e}.finder input:hover{border-color:rgba(255,255,255,.14)}.finder input:focus,.finder input:focus-visible{outline:0;background:rgba(255,255,255,.06);border-color:rgba(160,139,255,.5);box-shadow:0 0 0 3px rgba(160,139,255,.12)}.finder .list{gap:0;padding:2px 6px 8px;overscroll-behavior:contain;scrollbar-width:thin;scrollbar-color:rgba(255,255,255,.16) transparent}.finder .group{position:static;padding:12px 10px 4px;font-size:11.5px;font-weight:500;letter-spacing:0;text-transform:none;color:#8a8a9a;background:none}.finder .list>.group:first-child{padding-top:6px}.finder .item{width:100%;height:36px;gap:10px;padding:0 10px 0 8px;justify-content:flex-start;border-radius:9px;font-weight:400;font-size:13px;transition:background .1s}.finder .item:hover{background:rgba(255,255,255,.06)}.finder .item:active{background:rgba(255,255,255,.09)}.finder .item:focus-visible{outline:0;background:rgba(255,255,255,.07);box-shadow:inset 0 0 0 1.5px rgba(160,139,255,.55)}.finder .thumb{display:inline-flex;align-items:center;justify-content:center;flex:none;width:24px;height:24px;border-radius:7px;background:rgba(255,255,255,.06);color:#a3a3b2}.finder .thumb svg{width:14px;height:14px}.finder .name{flex:0 1 auto;min-width:0;overflow:hidden;text-overflow:ellipsis;color:#ececf1}.finder .dev{flex:none;margin-left:-5px;font-size:12px;color:#7f7f8e}.finder .tick{flex:none;margin-left:auto;display:inline-flex;color:#b9a8ff}.finder .tick svg{width:15px;height:15px;stroke-width:2.2}.finder .item[aria-current=\"true\"]{background:rgba(160,139,255,.12);color:#fff}.finder .item[aria-current=\"true\"]:hover{background:rgba(160,139,255,.18)}.finder .item[aria-current=\"true\"] .thumb{background:rgba(160,139,255,.22);color:#d3c9ff}.finder .item[aria-current=\"true\"] .name{color:#fff;font-weight:500}.finder .empty{padding:18px 10px;text-align:center;color:#8a8a9a}@media (prefers-reduced-motion:reduce){.finder,.finder input,.finder .item{transition:none}}.sep{width:1px;height:18px;margin:0 3px;background:rgba(255,255,255,.12)}.board{max-width:220px;overflow:hidden;text-overflow:ellipsis}.count{color:#8e8e9a;font-variant-numeric:tabular-nums}.muted{color:#8e8e9a}.panel{pointer-events:auto;position:absolute;bottom:46px;left:50%;transform:translateX(-50%);display:flex;flex-direction:column;gap:6px;width:min(400px,calc(100vw - 24px));max-height:min(60vh,500px);padding:6px;box-sizing:border-box;border-radius:12px;background:rgba(24,24,30,.97);color:#e9e9ee;border:1px solid rgba(255,255,255,.1);box-shadow:0 12px 36px rgba(0,0,0,.45)}.panel[hidden],.bar[hidden],.pill[hidden],.error[hidden]{display:none}input{all:unset;box-sizing:border-box;width:100%;height:32px;padding:0 10px;border-radius:8px;background:rgba(255,255,255,.07);color:#fff;font-weight:400}.list{display:flex;flex-direction:column;gap:1px;overflow:auto}.list button{width:100%;flex:none;justify-content:flex-start;font-weight:400;overflow:hidden;text-overflow:ellipsis}.empty{padding:8px 10px;color:#8e8e9a;font-weight:400}.error{pointer-events:auto;position:fixed;left:50%;top:50%;transform:translate(-50%,-50%);width:min(520px,calc(100vw - 32px));box-sizing:border-box;padding:18px 18px 14px;border-radius:14px;background:#1c1c22;color:#e9e9ee;border:1px solid rgba(255,107,107,.35);box-shadow:0 16px 48px rgba(0,0,0,.5);font-weight:400;line-height:1.45}.error h2{margin:0 0 6px;font-size:15px;font-weight:600;color:#ff8f8f}.error p{margin:0 0 10px;color:#b6b6c0}.error pre{margin:0 0 12px;max-height:180px;overflow:auto;padding:10px;border-radius:8px;background:rgba(255,255,255,.05);color:#f1f1f4;font:12px/1.5 ui-monospace,SFMono-Regular,Menlo,monospace;white-space:pre-wrap;word-break:break-word}.error .actions{display:flex;gap:6px;flex-wrap:wrap}.error .actions button{background:rgba(255,255,255,.08)}.error .actions button.primary{background:#7c5cff;color:#fff}.error .actions button[aria-disabled=\"true\"]{opacity:.7;cursor:default}.error .done{display:inline-flex;align-items:center;height:28px;padding:0 10px;border-radius:7px;background:rgba(124,92,255,.18);color:#d3c9ff}.error{transition:opacity .16s ease,transform .16s ease}.error[data-closing]{opacity:0;transform:translate(-50%,calc(-50% + 6px)) scale(.98);pointer-events:none}.copybuf{position:fixed;left:-9999px;top:0;opacity:0}@media (prefers-reduced-motion:reduce){.error{transition:none}}@media (max-width:560px){.board{max-width:130px}.count{display:none}.finder{left:8px;right:8px;width:auto;max-height:min(68vh,520px);border-radius:16px;transform:translateY(10px) scale(.98)}.finder[data-open]{transform:none}.finder input{font-size:16px;height:38px}.finder .search svg{top:19px}.finder .item{height:42px}}";
  root.appendChild(style);

  var toast = make('div', { class: 'toast', role: 'status', hidden: '' });
  root.appendChild(toast);
  var toastTimer = 0;
  applied = function () {
    toast.textContent = T('Updated');
    toast.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(function () { toast.hidden = true; }, 1200);
    renderTweaks();
    reportState();
  };

  var card = make('div', { class: 'error', role: 'alert', hidden: '' });
  root.appendChild(card);
  var boards = [];
  var paint = function () {};
  // «Send to the chat» asks the host to send the error to the design's chat (`tk:board-error`); the card says it is there only
  // when the host answers (`tk:board-error-ack`). Only a host with a chat offers it (`tk:board-chat {on}`); elsewhere the
  // card offers to copy the error.
  var chatHost = false;
  // A capable editor draws the diagnostic outside the device. This is a
  // passive notice, never the existing send-to-chat command.
  var issueHost = false;
  var lastIssue = null;
  var issueBlank = false;
  function tellIssue() {
    var first = errors[0] || null;
    var blank = !!first && pageBlank();
    if (first === lastIssue && issueBlank === blank) return;
    lastIssue = first;
    issueBlank = blank;
    parentWin.postMessage(first ? {
      type: 'tk:board-issue', blank: blank, message: first.message.slice(0, 600), stack: first.stack.slice(0, 1500)
    } : { type: 'tk:board-issue', clear: true }, hostOrigin);
  }
  var sentErrors = {};
  var pendingTimer = 0;
  var ERROR_TEXT_MAX = 600;
  // A board that throws on every render reports the same error again and again: the card is drawn once for it, or a
  // press on a button meets a new button on its release and clicks nothing. Hidden stays hidden for that error.
  var drawn = '';
  var dismissed = {};
  var closing = 0;
  function errorKey(error) { return location.pathname + location.search + '\n' + error.message; }
  function redrawError() { drawn = ''; showError(); }
  function sendToChat(error, key) {
    if (!parentWin || !chatHost) return;
    try { parentWin.postMessage({ type: 'tk:board-error', url: location.href, message: error.message, stack: error.stack }, hostOrigin); } catch (e) { return; }
    sentErrors[key] = 'pending';
    clearTimeout(pendingTimer);
    // No answer: the host could not take it; the button is offered again.
    pendingTimer = setTimeout(function () { if (sentErrors[key] === 'pending') { delete sentErrors[key]; redrawError(); } }, 4000);
    redrawError();
  }
  window.addEventListener('message', function (event) {
    var data = event.data;
    if (!parentWin || event.source !== parentWin || event.origin !== hostOrigin || !data || typeof data !== 'object') return;
    if (data.type === 'tk:board-chat' && typeof data.on === 'boolean') {
      chatHost = data.on;
      issueHost = chatHost && !guest && data.issues === true;
      redrawError();
    }
    if (data.type === 'tk:board-error-ack' && typeof data.message === 'string' && errors.length) {
      var first = errors[0];
      if (String(first.message).trim().slice(0, ERROR_TEXT_MAX) !== data.message) return;
      clearTimeout(pendingTimer);
      sentErrors[errorKey(first)] = 'sent';
      redrawError();
    }
  });
  // The page's frame may not let the clipboard be written to: a selected text is copied the old way then.
  function copyText(text, done) {
    var fallback = function () {
      var area = make('textarea', { class: 'copybuf', readonly: '', 'aria-hidden': 'true', tabindex: '-1' });
      area.value = text;
      root.appendChild(area);
      area.select();
      var ok = false;
      try { ok = document.execCommand('copy'); } catch (e) { ok = false; }
      root.removeChild(area);
      done(ok);
    };
    if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      navigator.clipboard.writeText(text).then(function () { done(true); }, fallback);
    } else fallback();
  }
  function hideCard() {
    if (card.hidden || card.hasAttribute('data-closing')) return;
    card.setAttribute('data-closing', '');
    clearTimeout(closing);
    closing = setTimeout(function () { card.hidden = true; card.removeAttribute('data-closing'); }, 160);
  }
  function showError() {
    if (issueHost) {
      card.hidden = true;
      tellIssue();
      return;
    }
    if (!errors.length || dismissed[errorKey(errors[0])]) {
      if (!card.hasAttribute('data-closing')) card.hidden = true;
      return;
    }
    var first = errors[0];
    var key = errorKey(first);
    var withChat = !!parentWin && chatHost;
    var state = withChat ? sentErrors[key] || 'idle' : 'local';
    var shape = key + '\n' + state + '\n' + (boards.length > 1);
    if (shape === drawn && !card.hidden) return;
    drawn = shape;
    clearTimeout(closing);
    card.removeAttribute('data-closing');
    var focused = root.activeElement && card.contains(root.activeElement) ? root.activeElement.getAttribute('data-act') : null;
    card.textContent = '';
    card.appendChild(make('h2', {}, T('The board did not render')));
    card.appendChild(make('p', {}, state === 'sent' ? T('The error is sent to the chat: the agent is looking into it.') : state === 'local' ? T('The error is in the design\'s own code, not in the panel: it fails the same way in Claude Design.') : T('The error is in the design\'s code. Send it to the chat, and the agent will find the cause and fix it.')));
    card.appendChild(make('pre', {}, first.message + (first.stack ? '\n\n' + first.stack.split('\n').slice(0, 6).join('\n') : '')));
    var actions = make('div', { class: 'actions' });
    if (state === 'sent') actions.appendChild(make('span', { class: 'done', role: 'status' }, T('In the chat ✓')));
    else if (withChat) {
      var chat = make('button', { type: 'button', class: 'primary', 'data-act': 'chat' }, state === 'pending' ? T('Sending…') : T('Send to the chat'));
      if (state === 'pending') chat.setAttribute('aria-disabled', 'true');
      chat.addEventListener('click', function () { if (sentErrors[key] !== 'pending') sendToChat(first, key); });
      actions.appendChild(chat);
    }
    var copy = make('button', { type: 'button', 'data-act': 'copy' }, T('Copy'));
    copy.addEventListener('click', function () {
      copyText(location.href + '\n' + first.message + '\n' + first.stack, function (ok) {
        copy.textContent = ok ? T('Copied') : T('Could not copy');
        copy.focus();
      });
    });
    actions.appendChild(copy);
    if (boards.length > 1) {
      var skip = make('button', { type: 'button', 'data-act': 'skip' }, T('Next board'));
      skip.addEventListener('click', function () { step(1); });
      actions.appendChild(skip);
    }
    var hide = make('button', { type: 'button', 'data-act': 'hide' }, T('Hide'));
    hide.addEventListener('click', function () { dismissed[key] = true; drawn = ''; hideCard(); });
    actions.appendChild(hide);
    card.appendChild(actions);
    card.hidden = false;
    // A redraw keeps the keyboard where it was.
    var again = focused && card.querySelector('[data-act="' + focused + '"]');
    if (again) again.focus();
  }
  onError = function () { setTimeout(showError, 0); };

  var boardAddress = location.pathname + location.search;
  function go(href, push) {
    var target = carryTheme(href);
    if (drawInPlace(target)) {
      if (push !== false) history.pushState(null, '', target);
      boardAddress = location.pathname + location.search;
      paint();
      setTimeout(showError, 0);
      return;
    }
    location.href = target;
  }
  function step(delta) {
    if (!boards.length) return;
    var index = -1;
    for (var i = 0; i < boards.length; i += 1) if (isBoard(boards[i].href)) { index = i; break; }
    go(boards[index < 0 ? 0 : (index + delta + boards.length) % boards.length].href);
  }
  window.addEventListener('popstate', function () {
    // A fragment change also fires popstate. Keep the board and its local state mounted.
    var address = location.pathname + location.search;
    if (address === boardAddress) return;
    boardAddress = address;
    if (!drawInPlace(location.href)) { location.reload(); return; }
    paint();
    setTimeout(showError, 0);
  });

  if (!guest) fetch('/__lib/boards?a=' + encodeURIComponent(id), { cache: 'no-store' })
    .then(function (response) { return response.ok ? response.json() : null; })
    .then(function (data) { if (data && data.boards && data.boards.length) mount(data.boards); }, function () {});

  // "States": a floating panel with the board's settings — screen state, theme, desktop or phone, and
  // every prop the board declares (data-props: flags like a skeleton, enums, text). It moves, folds and closes;
  // an agent drives it too ({{cli}} design panel), and the page tells the server what it shows.
  var PANEL_POS = 'tk-lib-tweaks-pos';
  var PANEL_OPEN = 'tk-lib-tweaks-open';
  var PANEL_FOLDED = 'tk-lib-tweaks-folded';
  var THEMES = [{ value: 'dark', text: T('Dark') }, { value: 'light', text: T('Light') }];
  // The suffix of a phone board's title in the projects this panel serves: compared with titles, so it stays Russian.
  var MOBILE_SUFFIX = ' · Мобильная';
  var PROP_LABELS = { variant: T('State'), theme: T('Theme'), loading: T('Loading'), skeleton: T('Skeleton'), empty: T('Empty'), error: T('Error') };
  var tweaks = make('section', { class: 'tweaks', 'aria-label': T('Board states'), hidden: '' });
  root.appendChild(tweaks);
  var tweaksOpen = stored(PANEL_OPEN) === '1';
  var tweaksFolded = stored(PANEL_FOLDED) === '1';
  function currentBoard() {
    for (var i = 0; i < boards.length; i += 1) if (isBoard(boards[i].href)) return boards[i];
    return null;
  }
  function siblingOf(board, phone) {
    if (!board) return null;
    var base = board.title.split(MOBILE_SUFFIX).join('');
    var wanted = phone ? base + MOBILE_SUFFIX : base;
    for (var i = 0; i < boards.length; i += 1) if (boards[i].title === wanted) return boards[i];
    return null;
  }
  function readControls() {
    var items = [];
    if (isDesignBoard()) {
      var name = window.__dcRootName();
      var entry = window.__dcRegistry && window.__dcRegistry[name];
      var meta = entry && entry.propsMeta || {};
      var overrides = entry && entry.propOverrides || {};
      Object.keys(meta).forEach(function (key) {
        var item = meta[key] || {};
        items.push({
          name: key,
          label: item.label || PROP_LABELS[key] || key,
          section: item.section || T('Properties'),
          editor: item.editor || typeof item.default,
          options: (item.options || []).map(function (option) { return { value: option, text: label(String(option)) }; }),
          value: Object.prototype.hasOwnProperty.call(overrides, key) ? overrides[key] : item.default,
          def: item.default,
          min: item.min, max: item.max, step: item.step,
          live: true
        });
      });
      return items;
    }
    var board = currentBoard();
    var tweak = board && board.tweaks;
    if (tweak && tweak.variants && tweak.variants.length > 1) {
      items.push({ name: 'variant', label: T('State'), section: T('Screen'), editor: 'enum', value: here().searchParams.get('v') || tweak.variants[0], def: tweak.variants[0],
        options: tweak.variants.map(function (variant) { return { value: variant, text: label(variant) }; }) });
    }
    if (tweak && tweak.themes) items.push({ name: 'theme', label: T('Theme'), section: T('Screen'), editor: 'enum', value: here().searchParams.get('theme') || 'dark', def: 'dark', options: THEMES });
    return items;
  }
  function setControl(item, value) {
    noteTweak(item.name, value);
    if (item.live) {
      var name = window.__dcRootName();
      var entry = window.__dcRegistry && window.__dcRegistry[name];
      var next = {};
      var current = entry && entry.propOverrides || {};
      for (var key in current) next[key] = current[key];
      next[item.name] = value;
      window.__dcSetProps(name, next);
      setTimeout(function () { renderTweaks(); reportState(); tellHost(false); }, 0);
      return;
    }
    if (item.name === 'variant') go(withParam('v', String(value)));
    if (item.name === 'theme') go(withParam('theme', String(value)));
    setTimeout(function () { tellHost(false); }, 0);
  }
  function chips(options, isOn, pick) {
    var row = make('div', { class: 'chips', role: 'group' });
    options.forEach(function (option) {
      var chip = make('button', { type: 'button', 'aria-pressed': String(isOn(option)) }, option.text);
      chip.addEventListener('click', function () { pick(option); });
      row.appendChild(chip);
    });
    return row;
  }
  function controlRow(item) {
    var row = make('div', { class: 'control' });
    row.appendChild(make('span', { class: 'control-label' }, item.label));
    if (item.editor === 'boolean') {
      var toggle = make('button', { type: 'button', role: 'switch', class: 'switch', 'aria-checked': String(item.value === true), 'aria-label': item.label });
      toggle.addEventListener('click', function () { setControl(item, item.value !== true); });
      row.appendChild(toggle);
    } else if (item.options && item.options.length) {
      row.appendChild(chips(item.options, function (option) { return option.value === item.value; }, function (option) { setControl(item, option.value); }));
    } else {
      var field = make('input', { type: isNumeric(item) ? 'number' : 'text', step: 'any', value: item.value === undefined || item.value === null ? '' : String(item.value), 'aria-label': item.label });
      var commit = function () { putControl(item, field.value); };
      field.addEventListener('change', commit);
      row.appendChild(field);
    }
    return row;
  }
  function renderTweaks() {
    tweaks.hidden = hosted || !tweaksOpen || !boards.length;
    if (tweaks.hidden) return;
    tweaks.textContent = '';
    tweaks.toggleAttribute('data-folded', tweaksFolded);
    var head = make('header', { class: 'tweaks-head' });
    head.appendChild(make('span', { class: 'tweaks-title' }, T('States')));
    var fold = iconButton(tweaksFolded ? 'down' : 'hide', tweaksFolded ? T('Expand') : T('Collapse'));
    fold.addEventListener('click', function () { tweaksFolded = !tweaksFolded; store(PANEL_FOLDED, tweaksFolded ? '1' : ''); renderTweaks(); reportState(); });
    var close = iconButton('close', T('Close'));
    close.addEventListener('click', function () { showTweaks(false); });
    head.appendChild(fold);
    head.appendChild(close);
    tweaks.appendChild(head);
    dragBy(head);
    if (tweaksFolded) return;
    var body = make('div', { class: 'tweaks-body' });
    var board = currentBoard();
    var desktop = siblingOf(board, false);
    var phone = siblingOf(board, true);
    if (board && desktop && phone) {
      var view = make('div', { class: 'section' });
      view.appendChild(make('h3', {}, T('View')));
      var onPhone = board === phone;
      view.appendChild(chips([{ value: 'desktop', text: T('Desktop') }, { value: 'phone', text: T('Phone') }],
        function (option) { return (option.value === 'phone') === onPhone; },
        function (option) { var target = option.value === 'phone' ? phone : desktop; if (target !== board) go(target.href); }));
      body.appendChild(view);
    }
    var sections = {};
    var order = [];
    readControls().forEach(function (item) {
      if (!sections[item.section]) { sections[item.section] = []; order.push(item.section); }
      sections[item.section].push(item);
    });
    order.forEach(function (name) {
      var section = make('div', { class: 'section' });
      section.appendChild(make('h3', {}, name));
      sections[name].forEach(function (item) { section.appendChild(controlRow(item)); });
      body.appendChild(section);
    });
    if (!order.length && !(desktop && phone)) body.appendChild(make('p', { class: 'muted' }, T('This board has no settings: ask the agent to add properties to data-props.')));
    tweaks.appendChild(body);
    placeTweaks();
  }
  function placeTweaks() {
    var saved = null;
    try { saved = JSON.parse(stored(PANEL_POS) || 'null'); } catch (e) {}
    var width = tweaks.offsetWidth || 300;
    var height = tweaks.offsetHeight || 200;
    var x = saved ? saved.x : window.innerWidth - width - 16;
    var y = saved ? saved.y : 56;
    tweaks.style.left = Math.max(8, Math.min(x, window.innerWidth - width - 8)) + 'px';
    tweaks.style.top = Math.max(8, Math.min(y, window.innerHeight - Math.min(height, 120) - 8)) + 'px';
  }
  function dragBy(handle) {
    handle.addEventListener('pointerdown', function (event) {
      if (event.button !== 0 || event.composedPath()[0].closest('button')) return;
      var startX = event.clientX - tweaks.offsetLeft;
      var startY = event.clientY - tweaks.offsetTop;
      handle.setPointerCapture(event.pointerId);
      var move = function (moved) { store(PANEL_POS, JSON.stringify({ x: moved.clientX - startX, y: moved.clientY - startY })); placeTweaks(); };
      var up = function () { handle.removeEventListener('pointermove', move); handle.removeEventListener('pointerup', up); };
      handle.addEventListener('pointermove', move);
      handle.addEventListener('pointerup', up);
    });
  }
  window.addEventListener('resize', function () { if (!tweaks.hidden) placeTweaks(); });
  // A host that frames the board (the Designly site) draws these settings itself: it says so, the page then tells it
  // its controls and takes its changes, and the panel above stays shut. Messages are read only from the framing window.
  var parentWin = window.parent !== window ? window.parent : null;
  // The host that frames the board: the settings go only to it and are taken only from it.
  var hostOrigin = (function () {
    try {
      if (location.ancestorOrigins && location.ancestorOrigins.length) return location.ancestorOrigins[0];
      return document.referrer ? new URL(document.referrer).origin : null;
    } catch (e) { return null; }
  })();
  if (!hostOrigin) parentWin = null;
  // Only a platform page is talked to. On this machine's address the board is framed by the platform on another loopback
  // port, by a configured platform host or by the library itself (the server's frame-ancestors says the same); shown
  // through a preview slot (any other address), the slot's own frame-ancestors lets only the apps that opened it frame it.
  var PLATFORM_HOSTS = {{hosts}};
  var LOOPBACK = /^http:\/\/(localhost|127\.0\.0\.1|\[::1\])(:\d+)?$/;
  if (hostOrigin && hostOrigin !== location.origin && LOOPBACK.test(location.origin) && !LOOPBACK.test(hostOrigin) && PLATFORM_HOSTS.indexOf(hostOrigin) < 0) parentWin = null;
  var hosted = false;
  var told = '';
  var HOST_TEXT_MAX = 2000;
  function plain(value) { return value === null || value === undefined || typeof value === 'string' || typeof value === 'number' || typeof value === 'boolean'; }
  function tellHost(force) {
    if (!hosted || !parentWin) return;
    var items = readControls().filter(function (item) { return plain(item.value); }).map(function (item) {
      return {
        name: String(item.name), label: String(item.label), section: String(item.section), editor: String(item.editor),
        value: item.value === undefined ? null : item.value,
        def: plain(item.def) && item.def !== undefined ? item.def : null,
        options: (item.options || []).filter(function (option) { return plain(option.value); }).map(function (option) { return { value: option.value, text: String(option.text) }; }),
        min: typeof item.min === 'number' ? item.min : null, max: typeof item.max === 'number' ? item.max : null, step: typeof item.step === 'number' ? item.step : null
      };
    });
    var signature = JSON.stringify(items);
    if (!force && signature === told) return;
    told = signature;
    try { parentWin.postMessage({ type: 'tk:tweaks', controls: items }, hostOrigin); } catch (e) {}
  }
  var NUMBER_EDITORS = ['number', 'range', 'slider', 'int', 'integer', 'float'];
  function isNumeric(item) { return NUMBER_EDITORS.indexOf(item.editor) >= 0 || typeof item.value === 'number' || typeof item.def === 'number'; }
  // The value as the setting takes it: a command's and a link's words come as text or as a number ("7" of a list of texts
  // comes as 7). undefined: the setting does not take it.
  function fitValue(item, value) {
    if (item.options && item.options.length) {
      for (var i = 0; i < item.options.length; i += 1) if (String(item.options[i].value) === String(value)) return item.options[i].value;
      return undefined;
    }
    if (item.editor === 'boolean' || typeof item.def === 'boolean') return typeof value === 'boolean' ? value : value === 'true' || value === 1 ? true : value === 'false' || value === 0 ? false : undefined;
    if (isNumeric(item)) {
      var n = typeof value === 'string' && value.trim() !== '' ? Number(value) : value;
      return typeof n === 'number' && isFinite(n) ? n : undefined;
    }
    if (typeof value !== 'string' && typeof value !== 'number') return undefined;
    value = String(value);
    return value.length <= HOST_TEXT_MAX ? value : undefined;
  }
  function putControl(item, value) {
    value = fitValue(item, value);
    if (value !== undefined) setControl(item, value);
  }
  window.addEventListener('message', function (event) {
    var data = event.data;
    if (!parentWin || event.source !== parentWin || event.origin !== hostOrigin || !data || typeof data !== 'object') return;
    if (data.type === 'tk:tweaks-host') {
      if (building) tellHostDom({type:'tk:board-building'});
      hosted = data.on !== false;
      tweaksOpen = hosted && data.open === true;
      // The host draws its own boards bar over the frame: ours would be a second one.
      if (hosted) host.setAttribute('data-hosted', ''); else host.removeAttribute('data-hosted');
      renderTweaks();
      reportState();
      tellHost(true);
    }
    if (data.type === 'tk:anim-speed') setAnimSpeed(data.rate);
    if (data.type === 'tk:tweak' && hosted && typeof data.name === 'string') {
      readControls().forEach(function (item) { if (item.name === data.name) putControl(item, data.value); });
    }
  });
  // What the board has to offer grows after its first paint (the runtime draws it, the list of boards arrives): look again.
  setInterval(function () { tellHost(false); }, 1000);
  if (parentWin) { try { parentWin.postMessage({ type: 'tk:lib-ready', building: building }, hostOrigin); } catch (e) {} }
  // The phone the host draws round the page (`tk:phone`): what lies over its edges goes into the page's own
  // env(safe-area-inset-*), which a frame of a computer leaves at 0; the field typed in (`tk:field`) brings the host's
  // keyboard up, and the colour at the page's foot (`tk:paint`) goes under the glass bar of the browser.
  if (parentWin) (function () {
    var SIDES = ['top', 'right', 'bottom', 'left'];
    var ENV = /env\(\s*safe-area-inset-(top|right|bottom|left)\s*(?:,(?:[^()]|\([^()]*\))*)?\)/gi;
    var on = false, rewriting = false, timer = 0, paintTimer = 0, toldField = '', toldPaint = '';
    var seen = new WeakSet();
    function tell(message) { try { parentWin.postMessage(message, hostOrigin); } catch (e) {} }
    function rewrite(style) {
      var text = style && style.cssText;
      if (!text || text.indexOf('safe-area-inset-') < 0) return;
      var next = text.replace(ENV, function (all, side) { return 'var(--tk-safe-' + side.toLowerCase() + ', 0px)'; });
      if (next !== text) style.cssText = next;
    }
    function visit(rules) {
      for (var i = 0; i < rules.length; i += 1) {
        var rule = rules[i];
        if (!seen.has(rule)) { seen.add(rule); try { rewrite(rule.style); } catch (e) {} }
        if (rule.cssRules) visit(rule.cssRules);
      }
    }
    function sweep() {
      timer = 0;
      var sheets = Array.prototype.slice.call(document.styleSheets).concat(document.adoptedStyleSheets || []);
      // A sheet of another origin keeps its rules to itself.
      sheets.forEach(function (sheet) { try { visit(sheet.cssRules); } catch (e) {} });
    }
    function sweepSoon() { if (!timer) timer = setTimeout(sweep, 60); }
    function inline(root) {
      if (root.style) rewrite(root.style);
      if (root.querySelectorAll) Array.prototype.forEach.call(root.querySelectorAll('[style*="safe-area-inset-"]'), function (el) { rewrite(el.style); });
    }
    function startRewriting() {
      if (rewriting) return;
      rewriting = true;
      sweep();
      inline(document.documentElement);
      new MutationObserver(function (records) {
        records.forEach(function (record) {
          if (record.type === 'attributes') { rewrite(record.target.style); return; }
          var owner = record.target.nodeName === 'STYLE' || record.target.parentNode && record.target.parentNode.nodeName === 'STYLE';
          if (owner) sweepSoon();
          Array.prototype.forEach.call(record.addedNodes || [], function (node) {
            if (node.nodeType !== 1) return;
            if (node.nodeName === 'STYLE' || node.nodeName === 'LINK' || node.querySelector('style')) sweepSoon();
            inline(node);
          });
        });
      }).observe(document.documentElement, { subtree: true, childList: true, characterData: true, attributes: true, attributeFilter: ['style'] });
      document.addEventListener('load', sweepSoon, true);
    }
    var NO_KEYS = ['button', 'submit', 'reset', 'checkbox', 'radio', 'range', 'color', 'file', 'image', 'hidden', 'date', 'time', 'month', 'week', 'datetime-local'];
    function fieldKind() {
      var el = document.activeElement;
      if (!on || !el || el === host || el.disabled || el.readOnly) return '';
      // A field focused by the page itself, before any press, brings no keyboard up on a phone.
      if (navigator.userActivation && !navigator.userActivation.hasBeenActive) return '';
      var type = String(el.type || '').toLowerCase();
      var input = el.nodeName === 'INPUT' && NO_KEYS.indexOf(type) < 0;
      if (!input && el.nodeName !== 'TEXTAREA' && !el.isContentEditable) return '';
      var mode = String(el.inputMode || '').toLowerCase();
      if (mode === 'none') return '';
      return mode === 'numeric' || mode === 'decimal' || mode === 'tel' || !mode && (type === 'number' || type === 'tel') ? 'num' : 'text';
    }
    function tellField(force) {
      var kind = fieldKind();
      if (!force && kind === toldField) return;
      toldField = kind;
      tell({ type: 'tk:field', kind: kind });
    }
    // The page got shorter by the keyboard: the field typed in stays in sight.
    function showField() {
      if (!fieldKind()) return;
      var el = document.activeElement;
      var box = el.getBoundingClientRect();
      if (box.top < 0 || box.bottom > window.innerHeight - 8) el.scrollIntoView({ block: 'center', inline: 'nearest' });
    }
    function paint() {
      paintTimer = 0;
      if (!on) return;
      var el = document.elementFromPoint(3, window.innerHeight - 2);
      var color = '';
      for (; el && !color; el = el.parentElement) {
        var back = getComputedStyle(el).backgroundColor;
        if (/^rgb\(/.test(back)) color = back;
      }
      color = color || 'rgb(255, 255, 255)';
      if (color === toldPaint) return;
      toldPaint = color;
      tell({ type: 'tk:paint', color: color });
    }
    function paintSoon() { if (!paintTimer) paintTimer = setTimeout(paint, 160); }
    window.addEventListener('message', function (event) {
      var data = event.data;
      if (event.source !== parentWin || event.origin !== hostOrigin || !data || typeof data !== 'object') return;
      if (data.type === 'tk:field-blur') { if (fieldKind()) document.activeElement.blur(); return; }
      if (data.type !== 'tk:phone') return;
      on = data.on === true;
      var insets = data.insets && typeof data.insets === 'object' ? data.insets : {};
      var any = false;
      SIDES.forEach(function (side) {
        var n = on ? Number(insets[side]) || 0 : 0;
        n = Math.max(0, Math.min(200, n));
        if (n) any = true;
        document.documentElement.style.setProperty('--tk-safe-' + side, n + 'px');
      });
      if (any) startRewriting();
      toldPaint = '';
      tellField(true);
      paintSoon();
    });
    document.addEventListener('focusin', function () { if (on) { tellField(false); setTimeout(showField, 60); } });
    document.addEventListener('focusout', function () { if (on) setTimeout(function () { tellField(false); }, 0); });
    document.addEventListener('scroll', function () { if (on) paintSoon(); }, { capture: true, passive: true });
    window.addEventListener('resize', function () { if (on) { paintSoon(); setTimeout(showField, 30); } });
    addEventListener('load', function () { if (on) paintSoon(); });
    // The board draws itself after its load.
    setInterval(function () { if (on && !document.hidden) paintSoon(); }, 2000);
  })();

  // The page is drawn: its runtime has put something in its root and the fonts, pictures and videos of it are
  // in. Told once per load (tk:drawn): the host keeps its loader over the page until then, not over a blank page.
  function pageRoot() { return document.getElementById('dc-root') || document.getElementById('root') || document.body; }
  function tellDrawn() {
    // When the scaffold is filled the injected tag changes. refreshBoard
    // reloads the document on this change, so the real page signals readiness.
    if (building) return;
    var tries = 0;
    (function look() {
      var root = pageRoot();
      var has = !!root && Array.prototype.some.call(root.children, function (el) {
        return !domOurs(el) && el.tagName !== 'SCRIPT' && el.tagName !== 'STYLE' && el.tagName !== 'X-DC';
      });
      // The bare <x-dc> template (its support.js has not run: blocked, failed) is not a drawn page, and a page that never
      // draws is not told drawn either: the host's own wait gives up on it.
      if (!has) { if (tries++ < 100) setTimeout(look, 100); return; }
      boardDrawn(root || document.body).then(function () {
        if (issueHost) tellIssue();
        if (parentWin) { try { parentWin.postMessage({ type: 'tk:drawn' }, hostOrigin); } catch (e) {} }
      });
    })();
  }
  // The host asks whether the board is still there (tk:alive): one that answers nothing, or has nothing on it, is opened anew.
  function pageBlank() {
    var root = pageRoot();
    if (!root) return true;
    if (document.hidden || innerWidth === 0) return false;
    return !Array.prototype.some.call(root.querySelectorAll('*'), function (el) {
      if (/^(SCRIPT|STYLE|X-DC|TEMPLATE)$/.test(el.tagName) || domOurs(el) || el.closest('x-dc')) return false;
      var box = el.getBoundingClientRect();
      return box.width > 0 && box.height > 0;
    });
  }
  if (parentWin) window.addEventListener('message', function (event) {
    if (event.source !== parentWin || event.origin !== hostOrigin || !event.data || event.data.type !== 'tk:alive') return;
    try { parentWin.postMessage({ type: 'tk:alive', blank: pageBlank() }, hostOrigin); } catch (e) {}
  });
  // The page as it stands, for a PNG or a PDF of what the person sees (tk:snapshot): its DOM without scripts and without
  // our own marks, with the state a markup does not carry (fields, shadow roots, canvases, scrolled lists, frames).
  function snapshotOf(doc, top) {
    var here = doc.location || location;
    var dir = String(here.pathname || '').replace(/[^/]*$/, '');
    var origin = location.protocol + '//' + location.host;
    var inert = document.implementation.createHTMLDocument('');
    var OURS = '[data-tk-library-bar],[data-tk-library-mark],[data-tk-img-grp],[data-tk-img-btn],[data-artifact]';
    var ENV = /env\(\s*safe-area-inset-(top|right|bottom|left)\s*(?:,(?:[^()]|\([^()]*\))*)?\)/gi;
    function rulesOf(sheet) {
      try { return Array.prototype.map.call(sheet.cssRules, function (rule) { return rule.cssText; }); } catch (e) { return []; }
    }
    function styleOf(text) {
      var el = inert.createElement('style');
      el.textContent = text;
      return el;
    }
    function adopted(root) {
      return Array.prototype.map.call(root.adoptedStyleSheets || [], function (sheet) { return rulesOf(sheet).join('\n'); }).filter(Boolean);
    }
    function picture(el, w, h) {
      try {
        var paper = document.createElement('canvas');
        paper.width = w; paper.height = h;
        paper.getContext('2d').drawImage(el, 0, 0, w, h);
        return paper.toDataURL('image/png');
      } catch (e) { return ''; }
    }
    function visit(el, copy) {
      var kids = Array.prototype.slice.call(el.childNodes), copies = Array.prototype.slice.call(copy.childNodes);
      for (var i = 0; i < kids.length; i += 1) if (kids[i].nodeType === 1 && copies[i]) visit(kids[i], copies[i]);
      var name = String(el.localName).toLowerCase();
      var link = name === 'link' ? String(el.rel || '').toLowerCase() : '';
      if (domOurs(el) || el.matches(OURS) || /^(script|noscript|x-dc)$/.test(name) || /preload|prefetch/.test(link)
        || name === 'meta' && el.hasAttribute('http-equiv')) { copy.remove(); return; }
      Array.prototype.slice.call(copy.attributes).forEach(function (at) { if (/^on/i.test(at.name)) copy.removeAttribute(at.name); });
      copy.removeAttribute('loading');
      if (name === 'style') {
        if (String(el.textContent).trim()) copy.textContent = el.textContent.replace(ENV, function (all, side) { return 'var(--tk-safe-' + side.toLowerCase() + ', 0px)'; });
        else if (el.sheet) copy.textContent = rulesOf(el.sheet).join('\n');
      }
      if (link === 'stylesheet' && el.sheet) {
        var safe = rulesOf(el.sheet).filter(function (text) { return text.indexOf('--tk-safe-') >= 0; });
        if (safe.length) copy.after(styleOf(safe.join('\n')));
      }
      if (name === 'input') {
        if (el.type === 'checkbox' || el.type === 'radio') { if (el.checked) copy.setAttribute('checked', ''); else copy.removeAttribute('checked'); }
        else if (el.type !== 'file' && el.type !== 'password') copy.setAttribute('value', el.value);
      }
      if (name === 'option') { if (el.selected) copy.setAttribute('selected', ''); else copy.removeAttribute('selected'); }
      if (name === 'textarea') copy.textContent = el.value;
      if (name === 'img' && /^blob:/.test(el.currentSrc || el.src) && el.naturalWidth) {
        var data = picture(el, el.naturalWidth, el.naturalHeight);
        if (data) { copy.setAttribute('src', data); copy.removeAttribute('srcset'); }
      }
      if (name === 'canvas') {
        var drawn = '';
        try { drawn = el.toDataURL('image/png'); } catch (e) {}
        if (drawn) {
          var img = inert.createElement('img'), look = getComputedStyle(el);
          Array.prototype.forEach.call(copy.attributes, function (at) { img.setAttribute(at.name, at.value); });
          img.setAttribute('src', drawn);
          ['position', 'inset', 'display', 'width', 'height', 'z-index', 'object-fit'].forEach(function (prop) { img.style.setProperty(prop, look.getPropertyValue(prop)); });
          copy.replaceWith(img);
          copy = img;
        }
      }
      if (name === 'video' && el.videoWidth) {
        var frame = picture(el, el.videoWidth, el.videoHeight);
        if (frame) { copy.setAttribute('poster', frame); copy.removeAttribute('src'); copy.removeAttribute('autoplay'); copy.textContent = ''; }
      }
      if (name === 'iframe') {
        var inner = null;
        try { inner = el.contentDocument; } catch (e) {}
        if (inner && inner.documentElement && inner.body && inner.body.childNodes.length) {
          copy.setAttribute('srcdoc', snapshotOf(inner, dir));
          copy.removeAttribute('src');
        }
      }
      if (el.scrollTop || el.scrollLeft) copy.setAttribute('data-tk-scroll', Math.round(el.scrollLeft) + ',' + Math.round(el.scrollTop));
      if (el.shadowRoot) {
        var root = inert.createElement('template');
        root.setAttribute('shadowrootmode', 'open');
        Array.prototype.forEach.call(el.shadowRoot.childNodes, function (kid) {
          var twin = inert.importNode(kid, true);
          root.content.appendChild(twin);
          if (kid.nodeType === 1) visit(kid, twin);
        });
        adopted(el.shadowRoot).forEach(function (text) { root.content.appendChild(styleOf(text)); });
        copy.insertBefore(root, copy.firstChild);
      }
    }
    var page = inert.importNode(doc.documentElement, true);
    visit(doc.documentElement, page);
    page.removeAttribute('data-tk-scroll');
    var head = page.querySelector('head');
    if (head) adopted(doc).forEach(function (text) { head.appendChild(styleOf(text)); });
    if (head && top !== undefined && !head.querySelector('base')) {
      var base = inert.createElement('base');
      base.setAttribute('href', dir.indexOf(top) === 0 ? './' + dir.slice(top.length) : dir);
      head.insertBefore(base, head.firstChild);
    }
    var html = (doc.doctype ? '<!doctype html>' : '') + page.outerHTML;
    // The machine opens the page at an address of its own: what lies beside the board is named from the board.
    if (dir) html = html.split(origin + dir).join('./');
    return html.split(origin + '/').join('/');
  }
  if (parentWin) window.addEventListener('message', function (event) {
    var data = event.data;
    if (event.source !== parentWin || event.origin !== hostOrigin || !data || data.type !== 'tk:snapshot') return;
    var html = '';
    try { html = snapshotOf(document); } catch (e) {}
    try { parentWin.postMessage({ type: 'tk:snapshot', req: data.req, w: innerWidth, h: innerHeight, y: Math.round(scrollY), html: html }, hostOrigin); } catch (e) {}
  });
  if (document.readyState === 'complete') tellDrawn(); else addEventListener('load', tellDrawn, { once: true });

  // The canvas's zoom lives in the host: a pinch (a wheel with ctrl on a trackpad), ⌘/Ctrl + wheel and Safari's gesture
  // over the board would zoom the browser's page or nothing. They are told to the host as a wheel's delta at the cursor
  // (`tk:wheel`); the plain wheel stays the board's own scroll.
  if (parentWin) {
    var tellCanvas = function (message) { try { parentWin.postMessage(message, hostOrigin); } catch (e) {} };
    var wheelOf = function (event, dy) { tellCanvas({ type: 'tk:wheel', x: Number(event.clientX) || 0, y: Number(event.clientY) || 0, dy: dy }); };
    window.addEventListener('wheel', function (event) {
      if (!event.ctrlKey && !event.metaKey) return;
      event.preventDefault();
      wheelOf(event, Number(event.deltaY) || 0);
    }, { capture: true, passive: false });
    var gestureScale = 1;
    window.addEventListener('gesturestart', function (event) { event.preventDefault(); gestureScale = 1; }, { capture: true, passive: false });
    window.addEventListener('gesturechange', function (event) {
      event.preventDefault();
      var scale = Number(event.scale) || 1;
      wheelOf(event, -Math.log(scale / gestureScale) / 0.01);
      gestureScale = scale;
    }, { capture: true, passive: false });

    // On a canvas (`tk:canvas` from the host), what moves the canvas is told to the host instead of being the board's, as
    // the slot's bridge does: Space held (the canvas's hand; not in a field being typed in) and a drag with the middle
    // button, in the screen's pixels. The wheel stays the board's own scroll.
    var onCanvas = false;
    var spaceDown = false;
    var middle = null;
    var typing = function (target) {
      return !!target && typeof target.closest === 'function' &&
        target.closest('input:not([type="button"]):not([type="checkbox"]):not([type="radio"]):not([type="submit"]), textarea, select, [contenteditable]:not([contenteditable="false"])') !== null;
    };
    var tellSpace = function (down) {
      if (spaceDown === down) return;
      spaceDown = down;
      tellCanvas({ type: 'tk:space', down: down });
    };
    window.addEventListener('message', function (event) {
      var data = event.data;
      if (event.source !== parentWin || event.origin !== hostOrigin || !data || data.type !== 'tk:canvas' || typeof data.on !== 'boolean') return;
      onCanvas = data.on;
      if (!onCanvas) { tellSpace(false); middle = null; }
    });
    window.addEventListener('keydown', function (event) {
      if (!onCanvas || event.code !== 'Space' || event.ctrlKey || event.metaKey || event.altKey || typing(event.target)) return;
      event.preventDefault();
      if (!event.repeat) tellSpace(true);
    }, true);
    window.addEventListener('keyup', function (event) {
      if (event.code !== 'Space' || !spaceDown) return;
      event.preventDefault();
      tellSpace(false);
    }, true);
    window.addEventListener('blur', function () { tellSpace(false); });
    var middleDown = function (event) {
      if (!onCanvas || event.button !== 1) return;
      // No autoscroll and no paste of the selection: the press is the canvas's.
      event.preventDefault();
      if (event.type === 'pointerdown') middle = { x: Number(event.screenX) || 0, y: Number(event.screenY) || 0 };
    };
    window.addEventListener('pointerdown', middleDown, true);
    window.addEventListener('mousedown', middleDown, true);
    window.addEventListener('pointermove', function (event) {
      if (!middle) return;
      var x = Number(event.screenX) || 0, y = Number(event.screenY) || 0;
      tellCanvas({ type: 'tk:pan', dx: x - middle.x, dy: y - middle.y, by: 'drag' });
      middle = { x: x, y: y };
    }, true);
    var middleUp = function (event) { if (middle && (event.type !== 'pointerup' || event.button === 1)) middle = null; };
    window.addEventListener('pointerup', middleUp, true);
    window.addEventListener('pointercancel', middleUp, true);
  }

  // The host's DevTools read the page's DOM through this bridge: a branch of the tree asked for by a path of element
  // indices (bounded in depth and size), a node's box and computed styles, a frame drawn over a node, and one click that
  // picks a node. Only the host that framed the page is answered (the origin check above), and what goes back is tags,
  // ids, classes, a few words of a node's own text and numbers: never attribute values, scripts or styles' text.
  var DOM_SKIP = { SCRIPT: 1, STYLE: 1, NOSCRIPT: 1, TEMPLATE: 1 };
  var DOM_PATH_MAX = 64;
  var DOM_DEPTH_MAX = 6;
  var DOM_NODES_MAX = 400;
  var DOM_KIDS_MAX = 120;
  var DOM_STYLES = ['display', 'position', 'width', 'height', 'margin', 'padding', 'color', 'background-color', 'font-family', 'font-size', 'font-weight', 'line-height', 'border-radius', 'opacity', 'z-index', 'overflow'];
  var domMarkPath = null;
  var domInspecting = false;
  var domWatching = false;
  var domMark = null;
  function tellHostDom(message) {
    if (!parentWin) return;
    try { parentWin.postMessage(message, hostOrigin); } catch (e) {}
  }
  function domOurs(node) {
    return !!(node && node.nodeType === 1 && (node === domMark || node === host || (node.closest && node.closest('[data-tk-library-bar],[data-tk-library-mark]')) || node.hasAttribute('data-artifact')));
  }
  function domKids(el) {
    return Array.prototype.filter.call(el.children, function (child) { return !domOurs(child); });
  }
  function domPathOf(el) {
    var path = [];
    while (el && el !== document.documentElement) {
      var parent = el.parentElement;
      if (!parent) return null;
      path.unshift(domKids(parent).indexOf(el));
      if (path[0] < 0) return null;
      el = parent;
    }
    return path.length > DOM_PATH_MAX ? null : path;
  }
  function domAt(path) {
    var el = document.documentElement;
    for (var i = 0; i < path.length; i += 1) {
      el = domKids(el)[path[i]];
      if (!el) return null;
    }
    return el;
  }
  function domReadPath(value) {
    if (!Array.isArray(value) || value.length > DOM_PATH_MAX) return null;
    for (var i = 0; i < value.length; i += 1) if (typeof value[i] !== 'number' || value[i] % 1 !== 0 || value[i] < 0 || value[i] > 100000) return null;
    return value;
  }
  function domWords(el) {
    if (DOM_SKIP[el.tagName]) return '';
    var own = Array.prototype.filter.call(el.childNodes, function (child) { return child.nodeType === 3; }).map(function (child) { return child.nodeValue; }).join(' ').replace(/\s+/g, ' ').trim();
    return own.slice(0, 60);
  }
  function domNode(el, depth, budget) {
    var kids = domKids(el);
    var node = { tag: String(el.localName).slice(0, 32), n: kids.length };
    if (el.id) node.id = String(el.id).slice(0, 64);
    var classes = typeof el.className === 'string' ? el.className.trim() : '';
    if (classes) node.cls = classes.replace(/\s+/g, ' ').slice(0, 120);
    var words = domWords(el);
    if (words) node.text = words;
    budget.left -= 1;
    if (depth > 0 && kids.length) {
      node.kids = [];
      for (var i = 0; i < kids.length && i < DOM_KIDS_MAX && budget.left > 0; i += 1) node.kids.push(domNode(kids[i], depth - 1, budget));
      if (node.kids.length < kids.length) node.more = kids.length - node.kids.length;
    }
    return node;
  }
  function domBox(style, name) {
    var sides = ['top', 'right', 'bottom', 'left'].map(function (side) { return style.getPropertyValue(name + '-' + side); });
    return sides[0] === sides[1] && sides[1] === sides[2] && sides[2] === sides[3] ? sides[0] : sides.join(' ');
  }
  function domStyles(el) {
    var style = getComputedStyle(el);
    var out = {};
    DOM_STYLES.forEach(function (name) {
      var value = name === 'margin' || name === 'padding' ? domBox(style, name) : style.getPropertyValue(name);
      out[name] = String(value).slice(0, 120);
    });
    return out;
  }
  function domPlaceMark() {
    var el = domMarkPath ? domAt(domMarkPath) : null;
    if (!el || !domMark) { if (domMark) domMark.style.setProperty('display', 'none'); return; }
    var rect = el.getBoundingClientRect();
    var set = function (name, value) { domMark.style.setProperty(name, value); };
    set('display', 'block');
    set('left', rect.left + 'px');
    set('top', rect.top + 'px');
    set('width', rect.width + 'px');
    set('height', rect.height + 'px');
    var label = domMark.firstChild;
    var classes = typeof el.className === 'string' && el.className.trim() ? '.' + el.className.trim().split(/\s+/).slice(0, 3).join('.') : '';
    label.firstChild.textContent = String(el.localName) + (el.id ? '#' + el.id : '') + classes;
    label.lastChild.textContent = Math.round(rect.width) + ' × ' + Math.round(rect.height);
    // The label stands above the box; a box at the top edge takes it inside.
    label.style.setProperty('top', rect.top < 28 ? '6px' : 'auto');
    label.style.setProperty('bottom', rect.top < 28 ? 'auto' : 'calc(100% + 6px)');
    label.style.setProperty('left', rect.top < 28 ? '6px' : '0');
  }
  function domEnsureMark() {
    if (domMark) return;
    domMark = make('div', { 'data-tk-library-mark': '' });
    var label = make('span');
    label.appendChild(make('span'));
    label.appendChild(make('span'));
    domMark.appendChild(label);
    var box = { position: 'fixed', display: 'none', 'z-index': '2147483645', 'pointer-events': 'none', 'box-sizing': 'border-box', background: 'rgba(111, 168, 220, .36)', outline: '1px solid rgba(111, 168, 220, .95)' };
    Object.keys(box).forEach(function (name) { domMark.style.setProperty(name, box[name]); });
    var tag = { position: 'absolute', display: 'flex', gap: '8px', padding: '4px 8px', 'border-radius': '4px', background: '#1f2430', color: '#7dd3fc', font: '12px/16px ui-monospace, SFMono-Regular, Menlo, monospace', 'white-space': 'nowrap' };
    Object.keys(tag).forEach(function (name) { label.style.setProperty(name, tag[name]); });
    label.lastChild.style.setProperty('color', 'rgba(255, 255, 255, .7)');
    document.documentElement.appendChild(domMark);
  }
  function domMarkNode(path, reveal) {
    domMarkPath = path;
    if (path) {
      domEnsureMark();
      var el = domAt(path);
      if (el && reveal) { try { el.scrollIntoView({ block: 'nearest', inline: 'nearest' }); } catch (e) {} }
    }
    domPlaceMark();
  }
  var domFrame = 0;
  function domReplace() {
    if (!domMarkPath || domFrame) return;
    domFrame = requestAnimationFrame(function () { domFrame = 0; domPlaceMark(); });
  }
  window.addEventListener('scroll', domReplace, true);
  window.addEventListener('resize', domReplace);
  var domChangeTimer = 0;
  var domObserver = null;
  function domChanged() {
    clearTimeout(domChangeTimer);
    domChangeTimer = setTimeout(function () { tellHostDom({ type: 'tk:dom-changed' }); }, 400);
  }
  function domWatch(on) {
    domWatching = on;
    window[on ? 'addEventListener' : 'removeEventListener']('resize', domChanged);
    if (!on) { if (domObserver) domObserver.disconnect(); domObserver = null; return; }
    if (domObserver) return;
    domObserver = new MutationObserver(function (records) {
      var real = records.some(function (record) {
        if (domOurs(record.target)) return false;
        if (record.type !== 'childList') return true;
        return !Array.prototype.concat.call([], Array.prototype.slice.call(record.addedNodes), Array.prototype.slice.call(record.removedNodes)).every(domOurs);
      });
      if (real) domChanged();
    });
    domObserver.observe(document.documentElement, { childList: true, subtree: true, attributes: true, attributeFilter: ['class', 'id'] });
  }
  function domInspect(on) {
    if (domInspecting === on) return;
    domInspecting = on;
    var listen = on ? 'addEventListener' : 'removeEventListener';
    window[listen]('mousemove', domOver, true);
    ['click', 'mousedown', 'mouseup', 'pointerdown', 'pointerup', 'touchstart', 'touchend'].forEach(function (name) { window[listen](name, domSwallow, true); });
    window[listen]('keydown', domEscape, true);
    if (!on) domMarkNode(null, false);
  }
  function domTarget(event) {
    var el = event.target;
    return el && el.nodeType === 1 && !domOurs(el) ? el : null;
  }
  function domOver(event) {
    var el = domTarget(event);
    if (!el) return;
    domMarkNode(domPathOf(el), false);
  }
  function domSwallow(event) {
    if (!domTarget(event)) return;
    event.preventDefault();
    event.stopPropagation();
    if (event.type !== 'click') return;
    var path = domPathOf(event.target);
    domInspect(false);
    if (path) tellHostDom({ type: 'tk:dom-picked', path: path });
    else tellHostDom({ type: 'tk:dom-inspect', on: false });
  }
  function domEscape(event) {
    if (event.key !== 'Escape') return;
    domInspect(false);
    tellHostDom({ type: 'tk:dom-inspect', on: false });
  }
  window.addEventListener('message', function (event) {
    var data = event.data;
    if (!parentWin || event.source !== parentWin || event.origin !== hostOrigin || !data || typeof data !== 'object') return;
    if (data.type === 'tk:dom-tree') {
      var path = domReadPath(data.path);
      var req = typeof data.req === 'number' ? data.req : 0;
      if (!path) return;
      var el = domAt(path);
      var depth = Math.max(0, Math.min(DOM_DEPTH_MAX, typeof data.depth === 'number' ? Math.floor(data.depth) : 1));
      if (!el) { tellHostDom({ type: 'tk:dom-tree', req: req, path: path, gone: true }); return; }
      tellHostDom({ type: 'tk:dom-tree', req: req, path: path, node: domNode(el, depth, { left: DOM_NODES_MAX }) });
    }
    if (data.type === 'tk:dom-node') {
      var at = domReadPath(data.path);
      var ask = typeof data.req === 'number' ? data.req : 0;
      if (!at) return;
      var node = domAt(at);
      if (!node) { tellHostDom({ type: 'tk:dom-node', req: ask, path: at, gone: true }); return; }
      var rect = node.getBoundingClientRect();
      tellHostDom({
        type: 'tk:dom-node', req: ask, path: at, tag: String(node.localName).slice(0, 32), id: node.id ? String(node.id).slice(0, 64) : '',
        cls: typeof node.className === 'string' ? node.className.trim().replace(/\s+/g, ' ').slice(0, 120) : '', text: domWords(node),
        rect: { x: Math.round(rect.left + window.scrollX), y: Math.round(rect.top + window.scrollY), w: Math.round(rect.width), h: Math.round(rect.height) },
        viewport: { w: window.innerWidth, h: window.innerHeight }, styles: domStyles(node)
      });
    }
    if (data.type === 'tk:dom-mark') domMarkNode(data.path === null ? null : domReadPath(data.path), data.reveal === true);
    if (data.type === 'tk:dom-inspect' && typeof data.on === 'boolean') domInspect(data.on);
    if (data.type === 'tk:dom-watch' && typeof data.on === 'boolean') domWatch(data.on);
  });
  // The blocks the host's notes are pinned to (`tk:anchors`, by selector): the board tells where each shows (`tk:anchored`)
  // whenever something may have moved it, as the slot's bridge does (lib/hl-preview/bridge-core.ts): the whole box, the
  // part every clipping ancestor and the viewport leave, cut by what the board lays over a whole side, and whether
  // something covers all of it. Only to and from the host that framed the board; one look per frame, sent on a change.
  // A board shown through a preview slot has the slot's bridge too: it picks and follows the blocks, this script does not.
  var slotBridge = !!document.querySelector('script[src*="/__tk/bridge.js"]');
  var ANCHORS_MAX = 64;
  var anchorItems = [];
  var anchorFound = {};
  var anchorFrame = 0;
  var anchorLast = '';
  var anchorRunning = 0;
  var anchorBusyUntil = 0;
  var anchorSlow = 0;
  var anchorSizes = window.ResizeObserver ? new ResizeObserver(function () { anchorQueue(); }) : null;
  var anchorChanges = window.MutationObserver ? new MutationObserver(function () { anchorQueue(); }) : null;
  function anchorMeet(a, b) {
    var x = Math.max(a.x, b.x), y = Math.max(a.y, b.y);
    var right = Math.min(a.x + a.w, b.x + b.w), bottom = Math.min(a.y + a.h, b.y + b.h);
    return right > x && bottom > y ? { x: x, y: y, w: right - x, h: bottom - y } : null;
  }
  function anchorTrim(a, b) {
    var x = a.x, y = a.y, right = a.x + a.w, bottom = a.y + a.h;
    if (b.x <= x + 0.5 && b.x + b.w >= right - 0.5) {
      if (b.y <= y + 0.5 && b.y + b.h > y) y = b.y + b.h;
      else if (b.y + b.h >= bottom - 0.5 && b.y < bottom) bottom = b.y;
    } else if (b.y <= y + 0.5 && b.y + b.h >= bottom - 0.5) {
      if (b.x <= x + 0.5 && b.x + b.w > x) x = b.x + b.w;
      else if (b.x + b.w >= right - 0.5 && b.x < right) right = b.x;
    }
    return right > x && bottom > y ? { x: x, y: y, w: right - x, h: bottom - y } : null;
  }
  function anchorParent(node) { return node.assignedSlot || node.parentElement || (node.parentNode && node.parentNode.host) || null; }
  function anchorHolds(outer, inner) {
    for (var node = inner; node; node = anchorParent(node)) if (node === outer) return true;
    return false;
  }
  function anchorHoldsFixed(style) {
    return (style.transform && style.transform !== 'none') || (style.filter && style.filter !== 'none') ||
      (style.perspective && style.perspective !== 'none') || /paint|layout|strict|content/.test(String(style.contain || ''));
  }
  function anchorClip(el, box) {
    var far = 1e7, left = box, escape = getComputedStyle(el).position;
    for (var node = anchorParent(el); node && left; node = anchorParent(node)) {
      if (node === document.documentElement || node === document.body || node.nodeType !== 1) continue;
      var style = getComputedStyle(node);
      if (escape === 'fixed' && !anchorHoldsFixed(style)) continue;
      if (escape === 'absolute' && style.position === 'static' && !anchorHoldsFixed(style)) continue;
      escape = style.position;
      var cutX = style.overflowX !== 'visible', cutY = style.overflowY !== 'visible';
      if (!cutX && !cutY) continue;
      var rect = node.getBoundingClientRect();
      var kx = node.offsetWidth > 0 ? rect.width / node.offsetWidth : 1;
      var ky = node.offsetHeight > 0 ? rect.height / node.offsetHeight : 1;
      left = anchorMeet(left, {
        x: cutX ? rect.left + node.clientLeft * kx : -far, y: cutY ? rect.top + node.clientTop * ky : -far,
        w: cutX ? node.clientWidth * kx : 2 * far, h: cutY ? node.clientHeight * ky : 2 * far
      });
    }
    return left;
  }
  // What answers at a point, down through the open shadow roots (the document names the host of a component only).
  function anchorHit(x, y) {
    var hit = document.elementFromPoint(x, y);
    for (var depth = 0; hit && hit.shadowRoot && typeof hit.shadowRoot.elementFromPoint === 'function' && depth < 16; depth += 1) {
      var inner = hit.shadowRoot.elementFromPoint(x, y);
      if (!inner || inner === hit) break;
      hit = inner;
    }
    return hit;
  }
  function anchorUncover(el, shown) {
    function own(hit) { return !hit || anchorHolds(el, hit) || anchorHolds(hit, el); }
    function layer(hit) {
      var top = hit;
      for (var node = anchorParent(hit); node; node = anchorParent(node)) {
        if (node === document.body || node === document.documentElement || anchorHolds(node, el)) break;
        if (getComputedStyle(node).pointerEvents === 'none') break;
        top = node;
      }
      return top;
    }
    if (getComputedStyle(el).pointerEvents === 'none') return { shown: shown, covered: false };
    var left = shown;
    for (var round = 0; round < 4; round += 1) {
      var xs = left.w < 3 ? [left.x + left.w / 2] : [left.x + 1, left.x + left.w / 2, left.x + left.w - 1];
      var ys = left.h < 3 ? [left.y + left.h / 2] : [left.y + 1, left.y + left.h / 2, left.y + left.h - 1];
      var hits = [];
      ys.forEach(function (y) { xs.forEach(function (x) { hits.push(anchorHit(x, y)); }); });
      var others = hits.filter(function (hit, i) { return !own(hit) && hits.indexOf(hit) === i; });
      if (!others.length) return { shown: left, covered: false };
      var cut = false;
      for (var i = 0; i < others.length; i += 1) {
        var r = layer(others[i]).getBoundingClientRect();
        var next = anchorTrim(left, { x: r.left, y: r.top, w: r.width, h: r.height });
        if (!next) return { shown: null, covered: true };
        if (next.x !== left.x || next.y !== left.y || next.w !== left.w || next.h !== left.h) cut = true;
        left = next;
      }
      if (!cut) return hits.every(function (hit) { return !own(hit); }) ? { shown: null, covered: true } : { shown: left, covered: false };
    }
    return { shown: left, covered: false };
  }
  function anchorPack(b) {
    function round(v) { return Math.round(v * 100) / 100; }
    return b ? [round(b.x), round(b.y), round(b.w), round(b.h)] : null;
  }
  function anchorQuery(selector) {
    try { return selector ? document.querySelector(selector) : null; } catch (e) { return null; }
  }
  // By the number of its pick while it is the block its selector names (a number from a page loaded before may name
  // another block now), else the first that the selector finds.
  function anchorFind(item) {
    var el = item.pick === null ? null : pickedBlocks.get(item.pick);
    if (!el || !el.isConnected) return anchorQuery(item.selector);
    var fits = true;
    try { fits = !item.selector || el.matches(item.selector); } catch (e) { fits = true; }
    return fits ? el : anchorQuery(item.selector) || el;
  }
  function anchorLook() {
    anchorFrame = 0;
    if (!anchorItems.length || !parentWin) return;
    var root = document.documentElement;
    var view = { x: 0, y: 0, w: root.clientWidth || innerWidth, h: root.clientHeight || innerHeight };
    var out = anchorItems.map(function (item) {
      var el = anchorFound[item.key];
      if (!el || !el.isConnected) {
        el = anchorFind(item);
        if (el) { anchorFound[item.key] = el; if (anchorSizes) anchorSizes.observe(el); } else delete anchorFound[item.key];
      }
      if (!el) return { key: item.key, box: null, shown: null, covered: false };
      try {
        var r = el.getBoundingClientRect();
        var box = { x: r.left, y: r.top, w: r.width, h: r.height };
        var reach = anchorClip(el, box);
        var inView = reach ? anchorMeet(reach, view) : null;
        var seen = inView ? anchorUncover(el, inView) : { shown: null, covered: false };
        return { key: item.key, box: anchorPack(box), shown: anchorPack(seen.shown), covered: seen.covered };
      } catch (e) {
        return { key: item.key, box: null, shown: null, covered: false };
      }
    });
    var message = { type: 'tk:anchored', vw: view.w, vh: view.h, items: out };
    var text = JSON.stringify(message);
    if (text !== anchorLast) { anchorLast = text; try { parentWin.postMessage(message, hostOrigin); } catch (e) {} }
    // While something animates, every frame is looked at; a lost end event stops it after a while.
    if (anchorRunning > 0 && realDate() < anchorBusyUntil) anchorQueue(); else anchorRunning = 0;
  }
  function anchorQueue() { if (!anchorFrame && anchorItems.length) anchorFrame = requestAnimationFrame(anchorLook); }
  window.addEventListener('scroll', anchorQueue, { capture: true, passive: true });
  window.addEventListener('resize', anchorQueue);
  ['transitionrun', 'animationstart'].forEach(function (type) {
    window.addEventListener(type, function () { anchorRunning += 1; anchorBusyUntil = realDate() + 3000; anchorQueue(); }, true);
  });
  ['transitionend', 'transitioncancel', 'animationend', 'animationcancel'].forEach(function (type) {
    window.addEventListener(type, function () { anchorRunning = Math.max(0, anchorRunning - 1); anchorQueue(); }, true);
  });
  function setAnchors(raw) {
    if (!Array.isArray(raw) || raw.length > ANCHORS_MAX) return;
    var items = [];
    for (var i = 0; i < raw.length; i += 1) {
      var item = raw[i] || {};
      if (typeof item.key !== 'string' || !/^[\w.:~-]{1,64}$/.test(item.key) || typeof item.selector !== 'string' || item.selector.length > 512) return;
      if (item.pick !== null && !(typeof item.pick === 'number' && item.pick % 1 === 0 && item.pick >= 1)) return;
      items.push({ key: item.key, pick: item.pick === undefined ? null : item.pick, selector: item.selector });
    }
    var had = anchorItems.length > 0;
    anchorItems = items;
    anchorFound = {};
    anchorLast = '';
    if (anchorSizes) anchorSizes.disconnect();
    if (anchorChanges) anchorChanges.disconnect();
    clearInterval(anchorSlow);
    anchorSlow = 0;
    if (!items.length) {
      if (had && parentWin) { try { parentWin.postMessage({ type: 'tk:anchored', vw: 0, vh: 0, items: [] }, hostOrigin); } catch (e) {} }
      return;
    }
    if (anchorSizes) anchorSizes.observe(document.documentElement);
    if (anchorChanges) anchorChanges.observe(document.documentElement, { subtree: true, childList: true, attributes: true, characterData: true });
    // What moves without an event or an observer seeing it is caught by a slow look.
    anchorSlow = setInterval(anchorQueue, 500);
    anchorQueue();
  }
  window.addEventListener('message', function (event) {
    var data = event.data;
    if (!parentWin || event.source !== parentWin || event.origin !== hostOrigin || !data || typeof data !== 'object') return;
    if (data.type === 'tk:anchors' && !slotBridge) setAnchors(data.items);
  });
  // Picking a block for a note, as the slot's bridge does it (lib/hl-preview/bridge-core.ts), for a board shown without
  // that bridge: `tk:pick {on}` arms one pick, the block under the pointer is outlined, a click answers `tk:picked` with
  // the block (its number, selector, words, box and look) and ends the pick (`tk:pick {on: false}`), as Esc does; while
  // picking, presses and clicks are the pick's, so no link or control of the board acts. `tk:styles` tries the notes'
  // looks on the picked blocks by their numbers and answers `tk:styled` with the numbers it no longer has.
  var PICKED_MAX = 64;
  var picking = false;
  var pickBox = null;
  var pickLabel = null;
  var pickSeq = 0;
  var pickedBlocks = new Map();
  var lookKept = new Map();
  var LOOK_PROPS = { background: ['background-color', 'background-image'], radius: ['border-radius'], opacity: ['opacity'], size: ['font-size'], weight: ['font-weight'], color: ['color'], slant: ['font-style'], line: ['text-decoration-line'] };
  function pickHide() {
    if (pickBox) { pickBox.remove(); pickBox = null; pickLabel = null; }
  }
  function setPicking(on, report) {
    if (picking === on) return;
    picking = on;
    if (!on) pickHide();
    if (report && !on) tellHostDom({ type: 'tk:pick', on: false });
  }
  function pickHighlight(el) {
    if (!pickBox) {
      pickBox = document.createElement('div');
      pickBox.style.cssText = 'position:absolute;pointer-events:none;z-index:2147483647;box-sizing:border-box;border:2px dashed #8b5cf6;background:rgba(139,92,246,.12);border-radius:2px';
      pickLabel = document.createElement('div');
      pickLabel.style.cssText = 'position:absolute;left:-2px;bottom:100%;margin-bottom:2px;padding:1px 6px;font:12px/18px system-ui,sans-serif;color:#fff;background:#8b5cf6;border-radius:3px;white-space:nowrap';
      pickBox.appendChild(pickLabel);
      document.documentElement.appendChild(pickBox);
    }
    var rect = el.getBoundingClientRect();
    pickBox.style.left = rect.left + scrollX + 'px';
    pickBox.style.top = rect.top + scrollY + 'px';
    pickBox.style.width = rect.width + 'px';
    pickBox.style.height = rect.height + 'px';
    pickLabel.textContent = String(el.tagName).toLowerCase();
  }
  function pickable(target) {
    return !!target && target.nodeType === 1 && typeof target.getBoundingClientRect === 'function' && target !== pickBox && target !== pickLabel;
  }
  // A web component keeps its content in a shadow root: the first node of the composed path is the one under the pointer.
  function pickTarget(event) {
    var first = typeof event.composedPath === 'function' ? event.composedPath()[0] : null;
    return first && first.nodeType === 1 ? first : event.target;
  }
  /** `#id` when unique; otherwise up to four levels of `tag.class.class:nth-of-type(n)`, skipping long or hashed classes. */
  function pickSelector(el) {
    function escape(value) { return value.replace(/[^\w-]/g, function (c) { return '\\' + c; }); }
    function uniqueId(node) {
      var nodeId = node.id;
      if (typeof nodeId !== 'string' || !nodeId) return null;
      return document.querySelectorAll('[id="' + nodeId.replace(/["\\]/g, '\\$&') + '"]').length === 1 ? '#' + escape(nodeId) : null;
    }
    function hashed(name) {
      return name.length > 20 || /^\d/.test(name) || name.split(/[-_]/).some(function (part) { return part.length >= 5 && /\d/.test(part) && /[a-z]/i.test(part); });
    }
    function step(node) {
      var tag = String(node.tagName).toLowerCase();
      var classes = Array.prototype.filter.call(node.classList || [], function (name) { return !hashed(name); }).slice(0, 2);
      var parent = node.parentElement;
      var same = parent ? Array.prototype.filter.call(parent.children, function (sibling) { return sibling.tagName === node.tagName; }) : [];
      var nth = same.length > 1 ? ':nth-of-type(' + (same.indexOf(node) + 1) + ')' : '';
      return tag + classes.map(function (name) { return '.' + escape(name); }).join('') + nth;
    }
    var own = uniqueId(el);
    if (own) return own;
    var steps = [];
    for (var node = el; node && steps.length < 4; node = node.parentElement) {
      var tag = String(node.tagName).toLowerCase();
      if (tag === 'body' || tag === 'html') break;
      var nodeId = steps.length ? uniqueId(node) : null;
      if (nodeId) { steps.unshift(nodeId); break; }
      steps.unshift(step(node));
    }
    return steps.join(' > ');
  }
  function colorHex(value) {
    var context = document.createElement('canvas').getContext('2d');
    if (!context) return null;
    context.fillStyle = '#000000';
    context.fillStyle = value;
    var read = String(context.fillStyle);
    if (/^#[0-9a-f]{6}$/i.test(read)) return read.toLowerCase();
    var rgba = /^rgba\((\d+), (\d+), (\d+), ([\d.]+)\)$/.exec(read);
    if (!rgba || Number(rgba[4]) === 0) return null;
    return '#' + [rgba[1], rgba[2], rgba[3]].map(function (part) { return ('0' + Number(part).toString(16)).slice(-2); }).join('');
  }
  function readLook(el) {
    try {
      var style = getComputedStyle(el);
      var radius = /^(\d+(?:\.\d+)?)px$/.exec(String(style.borderTopLeftRadius));
      var opacity = parseFloat(String(style.opacity));
      var look = { background: colorHex(String(style.backgroundColor)), radius: radius ? Number(radius[1]) : null, opacity: isFinite(opacity) ? opacity : 1 };
      var size = parseFloat(String(style.fontSize));
      var weight = parseFloat(String(style.fontWeight));
      var lines = String(style.textDecorationLine || '');
      var line = ['underline', 'line-through'].filter(function (one) { return lines.indexOf(one) >= 0; }).join(' ');
      if (isFinite(size)) look.font = { size: size, weight: isFinite(weight) ? weight : 400, color: colorHex(String(style.color)), italic: String(style.fontStyle) === 'italic', line: line || 'none' };
      return look;
    } catch (e) { return null; }
  }
  /** Puts a look on the block (`!important`), keeping what the block had inline the first time a property is touched. */
  function applyLook(el, item, kept) {
    var values = {
      background: item.background === null ? null : [item.background, 'none'],
      radius: item.radius === null ? null : [item.radius + 'px'],
      opacity: item.opacity === null ? null : [String(item.opacity)],
      size: item.size === undefined || item.size === null ? null : [item.size + 'px'],
      weight: item.weight === undefined || item.weight === null ? null : [String(item.weight)],
      color: item.color === undefined || item.color === null ? null : [item.color],
      slant: item.slant ? [item.slant] : null,
      line: item.line ? [item.line] : null
    };
    Object.keys(LOOK_PROPS).forEach(function (group) {
      var wanted = values[group];
      LOOK_PROPS[group].forEach(function (property, index) {
        if (wanted === null) {
          if (!(property in kept)) return;
          var before = kept[property];
          if (before.value === '') el.style.removeProperty(property); else el.style.setProperty(property, before.value, before.priority);
          delete kept[property];
          return;
        }
        if (!(property in kept)) kept[property] = { value: el.style.getPropertyValue(property), priority: el.style.getPropertyPriority(property) };
        el.style.setProperty(property, wanted[index], 'important');
      });
    });
  }
  function restoreLook(el, kept) { applyLook(el, { background: null, radius: null, opacity: null }, kept); }
  function rememberPicked(el) {
    pickSeq += 1;
    pickedBlocks.set(pickSeq, el);
    if (pickedBlocks.size > PICKED_MAX) {
      var oldest = pickedBlocks.keys().next().value;
      var gone = pickedBlocks.get(oldest);
      if (lookKept.has(gone)) restoreLook(gone, lookKept.get(gone));
      lookKept.delete(gone);
      pickedBlocks.delete(oldest);
    }
    return pickSeq;
  }
  /** The set of looks as the host sent it: one item that is not right drops the whole set. */
  function readStyles(raw) {
    if (!Array.isArray(raw) || raw.length > PICKED_MAX) return null;
    for (var i = 0; i < raw.length; i += 1) {
      var item = raw[i];
      if (!item || typeof item !== 'object' || typeof item.id !== 'number' || item.id % 1 !== 0 || item.id < 1) return null;
      if (item.background !== null && !(typeof item.background === 'string' && /^#[0-9a-f]{6}$/i.test(item.background))) return null;
      if (item.radius !== null && !(typeof item.radius === 'number' && item.radius >= 0 && item.radius <= 1000)) return null;
      if (item.opacity !== null && !(typeof item.opacity === 'number' && item.opacity >= 0 && item.opacity <= 1)) return null;
      if (item.size !== undefined && item.size !== null && !(typeof item.size === 'number' && item.size > 0 && item.size <= 1000)) return null;
      if (item.weight !== undefined && item.weight !== null && !(typeof item.weight === 'number' && item.weight >= 100 && item.weight <= 900)) return null;
      if (item.color !== undefined && item.color !== null && !(typeof item.color === 'string' && /^#[0-9a-f]{6}$/i.test(item.color))) return null;
      if (item.slant !== undefined && item.slant !== null && item.slant !== 'italic' && item.slant !== 'normal') return null;
      if (item.line !== undefined && item.line !== null && !/^(?:none|underline|line-through|underline line-through)$/.test(item.line)) return null;
    }
    return raw;
  }
  function setStyles(items) {
    var wanted = new Set();
    var missing = [];
    items.forEach(function (item) {
      var el = pickedBlocks.get(item.id);
      if (!el || !el.isConnected) { missing.push(item.id); return; }
      wanted.add(el);
      if (!lookKept.has(el)) lookKept.set(el, {});
      applyLook(el, item, lookKept.get(el));
    });
    Array.from(lookKept.keys()).forEach(function (el) {
      if (wanted.has(el)) return;
      restoreLook(el, lookKept.get(el));
      lookKept.delete(el);
    });
    tellHostDom({ type: 'tk:styled', gone: missing });
  }
  if (parentWin && !slotBridge) {
    // point: where the block was clicked or held, in the board's pixels.
    var tellPicked = function (el, x, y) {
      var box = el.getBoundingClientRect();
      var message = {
        type: 'tk:picked', pick: rememberPicked(el), look: readLook(el), selector: pickSelector(el), tag: String(el.tagName).toLowerCase(),
        hl: hlOf(el), tpl: hlTpl(el), fp: hlPrint(el),
        text: String(el.innerText || el.textContent || '').replace(/\s+/g, ' ').trim().slice(0, 120),
        rect: { x: Math.round(box.left), y: Math.round(box.top), width: Math.round(box.width), height: Math.round(box.height) },
        outerHTML: String(el.outerHTML || '').slice(0, 2048), component: null, url: location.href, viewport: { w: innerWidth, h: innerHeight },
        point: [Math.round(x + scrollX), Math.round(y + scrollY)]
      };
      genTell(message, el);
      tellHostDom(message);
    };
    // The runtime's own card, bar and panels are pressed as they are: a pick never takes them.
    var ownUi = function (event) { return typeof event.composedPath === 'function' && event.composedPath().indexOf(host) >= 0; };
    var swallowPick = function (event) {
      if (!picking || ownUi(event)) return;
      event.preventDefault();
      event.stopPropagation();
      if (event.stopImmediatePropagation) event.stopImmediatePropagation();
    };
    ['pointerdown', 'pointerup', 'mousedown', 'mouseup', 'dblclick', 'auxclick', 'contextmenu'].forEach(function (type) {
      window.addEventListener(type, swallowPick, true);
    });
    window.addEventListener('pointermove', function (event) {
      if (!picking || ownUi(event)) return;
      var target = pickTarget(event);
      if (pickable(target)) pickHighlight(target);
    }, true);
    window.addEventListener('click', function (event) {
      if (!picking || ownUi(event)) return;
      swallowPick(event);
      var el = wholeBlock(pickTarget(event));
      if (!pickable(el)) return;
      tellPicked(el, event.clientX, event.clientY);
      setPicking(false, true);
    }, true);
    window.addEventListener('keydown', function (event) {
      if (!picking || event.key !== 'Escape') return;
      swallowPick(event);
      setPicking(false, true);
    }, true);
    // Another board or address ends the pick, as the bridge's navigation does.
    window.addEventListener('popstate', function () { setPicking(false, true); });
    // A guest on a touch screen comments by holding a finger on a block (`tk:hold {on}` arms it): a ring fills under the
    // finger, and after HOLD_MS without moving the block is picked as a click picks it; the click and the menu the
    // press would give are swallowed. Text is not selected and links give no preview while it is armed.
    var HOLD_MS = 600;
    var HOLD_SLOP = 10;
    var holdOn = false;
    var held = null;
    var holdQuiet = 0;
    var holdCss = null;
    var holdRing = null;
    function holdStyle(on) {
      var touch = !!window.matchMedia && window.matchMedia('(pointer: coarse)').matches;
      if (on && touch && !holdCss) {
        holdCss = document.createElement('style');
        holdCss.textContent = 'html{-webkit-touch-callout:none}html :not(input):not(textarea):not([contenteditable]){-webkit-user-select:none;user-select:none}'
          + '@keyframes tk-hold{from{transform:scale(.4);opacity:.2}to{transform:scale(1);opacity:1}}';
        document.documentElement.appendChild(holdCss);
      }
      if (!on && holdCss) { holdCss.remove(); holdCss = null; }
    }
    function holdEnd() {
      if (!held) return;
      clearTimeout(held.timer);
      held = null;
      if (holdRing) { holdRing.remove(); holdRing = null; }
    }
    function holdFire() {
      if (!held) return;
      var el = held.el;
      var x = held.x;
      var y = held.y;
      holdEnd();
      if (!pickable(el)) return;
      holdQuiet = realDate() + 900;
      try { if (navigator.vibrate) navigator.vibrate(12); } catch (e) {}
      tellPicked(el, x, y);
    }
    window.addEventListener('pointerdown', function (event) {
      holdEnd();
      if (!holdOn || picking || event.pointerType === 'mouse' || !event.isPrimary) return;
      var el = pickTarget(event);
      if (!pickable(el)) return;
      held = { x: event.clientX, y: event.clientY, el: el, timer: setTimeout(holdFire, HOLD_MS) };
      holdRing = document.createElement('div');
      holdRing.style.cssText = 'position:fixed;z-index:2147483647;pointer-events:none;width:56px;height:56px;margin:-28px 0 0 -28px;border-radius:50%;'
        + 'border:3px solid #8b5cf6;background:rgba(139,92,246,.14);animation:tk-hold ' + HOLD_MS + 'ms ease-out both;left:' + event.clientX + 'px;top:' + event.clientY + 'px';
      document.documentElement.appendChild(holdRing);
    }, true);
    window.addEventListener('pointermove', function (event) {
      if (held && Math.abs(event.clientX - held.x) + Math.abs(event.clientY - held.y) > HOLD_SLOP) holdEnd();
    }, true);
    ['pointerup', 'pointercancel', 'scroll'].forEach(function (type) { window.addEventListener(type, holdEnd, true); });
    // A phone gives its menu before the hold is done: the menu is the hold's then, and the block is picked at once.
    window.addEventListener('contextmenu', function (event) {
      if (!held && realDate() > holdQuiet) return;
      event.preventDefault();
      holdFire();
    }, true);
    window.addEventListener('click', function (event) {
      if (realDate() > holdQuiet) return;
      holdQuiet = 0;
      event.preventDefault();
      event.stopPropagation();
      if (event.stopImmediatePropagation) event.stopImmediatePropagation();
    }, true);
    // Undo and redo of the project: ⌘Z / Ctrl+Z, ⌘⇧Z / Ctrl+Shift+Z / Ctrl+Y go to the host, which steps the
    // project's history back and forth. A text being typed keeps the browser's own undo of its letters.
    if (!guest) {
      window.addEventListener('keydown', function (event) {
        if (event.defaultPrevented || event.altKey || !(event.metaKey || event.ctrlKey)) return;
        var redo = event.code === 'KeyY' ? !event.metaKey : event.code === 'KeyZ' ? event.shiftKey : null;
        if (redo === null || (event.code === 'KeyY' && event.shiftKey)) return;
        var target = event.target;
        if (target && (target.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(target.tagName || ''))) return;
        event.preventDefault();
        tellHostDom({ type: 'tk:undo', redo: redo });
      });
    }
    // A guest's keys go to the page that frames the board, where they open and close the full screen and the comments and
    // step through a deck's slides (a deck's own keys are sent by the deck below).
    if (guest) {
      window.addEventListener('keydown', function (event) {
        var target = event.target;
        if (deckOn || picking || event.defaultPrevented || event.metaKey || event.ctrlKey || event.altKey) return;
        if (target && (target.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(target.tagName || ''))) return;
        var key = DECK_KEYS[event.code];
        if (key) tellHostDom({ type: 'tk:key', key: key });
      });
    }
    window.addEventListener('message', function (event) {
      var data = event.data;
      if (event.source !== parentWin || event.origin !== hostOrigin || !data || typeof data !== 'object') return;
      if (data.type === 'tk:pick' && typeof data.on === 'boolean') setPicking(data.on, false);
      if (data.type === 'tk:hold' && typeof data.on === 'boolean') {
        holdOn = data.on;
        holdStyle(data.on);
        if (!data.on) holdEnd();
      }
      if (data.type === 'tk:styles') {
        var items = readStyles(data.items);
        if (items) setStyles(items);
      }
    });
  }
  // The apps on in the document (internal/apps) mark elements of a board with data-hl-* attributes: data-hl-field binds
  // one to a field of an app. The host turns this on (`tk:hl {on}`) when an app is on in the document. A click on a bound
  // element is then the app's: it answers `tk:hl-click` with the element and its bindings instead of acting, and the host
  // opens the app's inspector on that field. The host also sends the marks of the checks and of the apps (`tk:hl-marks
  // {items: [{tpl, level, note}]}`, by the numbers of the engine); the board outlines the elements, whether or not an
  // app binds fields here. A picked block says
  // its bindings (`hl`), its number (`tpl`) and the board's fingerprint of it (`fp`) in `tk:picked`.
  var HL_COLORS = { error: '#dc2626', warning: '#d97706', info: '#2563eb', comment: '#7c3aed' };
  var HL_MAX = 12;
  var hlOn = false;
  var hlMarks = [];
  var hlLayer = null;
  function hlOf(el) {
    var out = null;
    var n = 0;
    for (var i = 0; el && el.attributes && i < el.attributes.length && n < HL_MAX; i += 1) {
      var attribute = el.attributes[i];
      if (attribute.name.indexOf('data-hl-') !== 0) continue;
      if (!out) out = {};
      out[attribute.name.slice(8)] = String(attribute.value).slice(0, 200);
      n += 1;
    }
    return out;
  }
  function hlTpl(el) {
    var n = el && el.getAttribute ? Number(el.getAttribute('data-dc-tpl')) : NaN;
    return isFinite(n) && n >= 0 && n % 1 === 0 && el.getAttribute('data-dc-tpl') !== '' ? n : null;
  }
  function hlPrint(el) {
    return typeof deckFingerprint === 'function' && hlTpl(el) !== null ? deckFingerprint(el) : '';
  }
  function hlDraw() {
    if (hlLayer) { hlLayer.remove(); hlLayer = null; }
    if (!hlMarks.length) return;
    hlLayer = document.createElement('div');
    hlLayer.setAttribute('data-tk-library-mark', '');
    hlLayer.style.cssText = 'position:absolute;left:0;top:0;width:0;height:0;pointer-events:none;z-index:2147483646';
    hlMarks.forEach(function (mark) {
      Array.prototype.forEach.call(document.querySelectorAll('[data-dc-tpl="' + mark.tpl + '"]'), function (el) {
        var box = el.getBoundingClientRect();
        if (!box.width && !box.height) return;
        var color = HL_COLORS[mark.level] || HL_COLORS.info;
        var frame = document.createElement('div');
        frame.style.cssText = 'position:absolute;box-sizing:border-box;pointer-events:none;border:2px solid ' + color + ';border-radius:3px;background:' + color + '1a;' +
          'left:' + (box.left + scrollX) + 'px;top:' + (box.top + scrollY) + 'px;width:' + box.width + 'px;height:' + box.height + 'px';
        var badge = document.createElement('div');
        badge.textContent = mark.level === 'comment' ? '✉' : '!';
        badge.title = mark.note;
        badge.style.cssText = 'position:absolute;right:-2px;top:-2px;transform:translateY(-100%);pointer-events:auto;cursor:default;min-width:18px;height:18px;padding:0 4px;box-sizing:border-box;' +
          'font:700 12px/18px system-ui,sans-serif;text-align:center;color:#fff;background:' + color + ';border-radius:9px';
        frame.appendChild(badge);
        hlLayer.appendChild(frame);
      });
    });
    document.documentElement.appendChild(hlLayer);
  }
  function hlReadMarks(raw) {
    if (!Array.isArray(raw) || raw.length > 400) return null;
    var out = [];
    for (var i = 0; i < raw.length; i += 1) {
      var item = raw[i];
      if (!item || typeof item !== 'object' || typeof item.tpl !== 'number' || item.tpl % 1 !== 0 || item.tpl < 0 || typeof item.note !== 'string') return null;
      out.push({ tpl: item.tpl, level: typeof item.level === 'string' && HL_COLORS[item.level] ? item.level : 'info', note: item.note.slice(0, 300) });
    }
    return out;
  }
  // Through a preview slot too: the slot's bridge picks and follows blocks, but knows nothing of the apps' marks and
  // bound elements.
  if (parentWin) {
    window.addEventListener('click', function (event) {
      if (!hlOn || picking || event.button !== 0) return;
      var target = pickTarget(event);
      var el = target && target.closest ? target.closest('[data-hl-field]') : null;
      if (!el) return;
      event.preventDefault();
      event.stopPropagation();
      if (event.stopImmediatePropagation) event.stopImmediatePropagation();
      var box = el.getBoundingClientRect();
      tellHostDom({
        type: 'tk:hl-click', field: String(el.getAttribute('data-hl-field')).slice(0, 80), hl: hlOf(el), tpl: hlTpl(el), fp: hlPrint(el),
        selector: pickSelector(el), tag: String(el.tagName).toLowerCase(),
        text: String(el.innerText || el.textContent || '').replace(/\s+/g, ' ').trim().slice(0, 120),
        rect: { x: Math.round(box.left), y: Math.round(box.top), width: Math.round(box.width), height: Math.round(box.height) },
        url: location.href
      });
    }, true);
    window.addEventListener('message', function (event) {
      var data = event.data;
      if (event.source !== parentWin || event.origin !== hostOrigin || !data || typeof data !== 'object') return;
      if (data.type === 'tk:hl' && typeof data.on === 'boolean') {
        hlOn = data.on;
        document.documentElement.toggleAttribute('data-tk-hl', hlOn);
        hlDraw();
      }
      if (data.type === 'tk:hl-marks') {
        var marks = hlReadMarks(data.items);
        if (marks) { hlMarks = marks; hlDraw(); }
      }
    });
    window.addEventListener('resize', function () { if (hlLayer) hlDraw(); });
    // The host learns of the board and which one it is; it answers with `tk:hl` and the marks.
    tellHostDom({ type: 'tk:hl-hello', url: location.href });
  }
  // A presentation's slide (the deck): the host that frames it turns the deck on (`tk:deck {on, mode}`) and the board
  // then tells what is under the pointer (`tk:deck-hover`: the block, its box, whether it was moved and may be), lets
  // the person edit a text in place where the template's text is plain (`tk:deck-select`, `tk:deck-text` on leaving it,
  // `tk:deck-dynamic` for a text the board's code fills), drags a free block with snapping to the centre and the 7% field
  // (`tk:deck-drag`), answers what is at a point (`tk:deck-hit`), shows the steps up to n (`tk:deck-step`), streams the
  // pointer while asked (`tk:deck-pointer`) and turns a touch held on the slide into a pick of that place (a ring at
  // 250 ms, `tk:deck-press`; the pick at 730 ms, `tk:picked` with its point; moving more than 10 px cancels). The host
  // previews styles and moves on a block (`tk:deck-style`, `tk:deck-move`), ends an edit in place (`tk:deck-done`) and
  // writes every change into the board's source itself.
  // Numbers are the engine's data-dc-tpl; places and sizes are the board's pixels.
  var DECK_INLINE = { b: 1, strong: 1, i: 1, em: 1, u: 1, s: 1, br: 1 };
  var DECK_MODES = { edit: 1, show: 1, rec: 1, guest: 1 };
  var DECK_SNAP = 6;
  var DECK_FIELD = 0.07;
  var DECK_DRAG_SLOP = 3;
  var DECK_RING_MS = 250;
  var DECK_OPEN_MS = 730;
  var DECK_PRESS_SLOP = 10;
  var DECK_HTML_MAX = 20000;
  var DECK_KEYS = { Escape: 'Escape', KeyF: 'f', KeyC: 'c', KeyP: 'p', KeyR: 'r', ArrowLeft: 'ArrowLeft', ArrowRight: 'ArrowRight', Space: 'Space' };
  var deckOn = false;
  var deckMode = 'edit';
  var deckStep = null;
  var deckAway = false, deckPaused = false;
  var heldVideos = new WeakMap();
  var deckPointer = false;
  var deckCss = null;
  var deckTpl = { src: null, nodes: null };
  var deckEditing = null;
  var deckHovered;
  var deckDrag = null;
  var deckPress = null;
  var deckSwallowClick = 0;
  var deckObserver = null;
  var deckTimer = 0;
  var deckReady = '';
  var deckPointerAt = 0;
  // The picture or empty block selected for drawing into (`tk:deck-select` of kind image or block).
  var deckVisual = null;
  function tellDeck(message) { tellHostDom(message); }
  function deckRound(v) { return Math.round(v * 10) / 10; }
  function deckRect(el) {
    var r = el.getBoundingClientRect();
    return [deckRound(r.left + scrollX), deckRound(r.top + scrollY), deckRound(r.width), deckRound(r.height)];
  }
  function deckNumber(el) {
    var raw = el && el.getAttribute ? el.getAttribute('data-dc-tpl') : null;
    // Number(null) is zero, but a node without an address is never the first label.
    return raw !== null && /^[0-9]+$/.test(raw) && Number.isSafeInteger(Number(raw)) ? Number(raw) : null;
  }
  // The template as the engine numbered it, parsed once per version: what each number's source holds.
  function deckTemplate() {
    if (typeof window.__dcAnnotatedTemplate !== 'function' || typeof window.__dcRootName !== 'function') return null;
    var src;
    try { src = window.__dcAnnotatedTemplate(window.__dcRootName()); } catch (e) { return null; }
    if (typeof src !== 'string') return null;
    if (src !== deckTpl.src) {
      var holder = document.createElement('template');
      //! nosemgrep: direct-inner-html-assignment
      holder.innerHTML = src; // the engine's own template, inert inside a <template>
      var nodes = {};
      Array.prototype.forEach.call(holder.content.querySelectorAll('[data-dc-tpl]'), function (node) {
        var n = node.getAttribute('data-dc-tpl');
        if (!(n in nodes)) nodes[n] = node;
      });
      deckTpl = { src: src, nodes: nodes };
    }
    return deckTpl.nodes;
  }
  function deckSourceOf(el) {
    var nodes = deckTemplate();
    var n = deckNumber(el);
    return nodes && n !== null ? nodes[n] || null : null;
  }
  // Capture identity before editing. A unique static id survives renumbering.
  // Anonymous labels must keep their slot and the same surrounding template size.
  function deckTextKey(el) {
    var source = deckSourceOf(el);
    if (!source) return undefined;
    var nodes = deckTemplate(), keys = Object.keys(nodes);
    var id = source.getAttribute('id') || '';
    if (id.trim() && id.length <= 256 && id.indexOf('{{') < 0 &&
        !keys.some(function (key) { return nodes[key] !== source && nodes[key].getAttribute('id') === id; })) {
      return 'id:' + id;
    }
    var slot = 'slot:' + source.localName + ':' + (keys.length - source.querySelectorAll('[data-dc-tpl]').length);
    for (var n = source; n; n = n.parentElement) {
      var step = n.getAttribute('data-step');
      if (/^[0-9]{1,9}$/.test(step)) return slot + ':' + step;
    }
    return slot;
  }
  // A text the deck edits in place: text and b strong i em u s br without attributes, nothing filled in by {{ }}.
  var DECK_RAW_TEXT = { script: 1, style: 1, textarea: 1, title: 1, xmp: 1, iframe: 1, noembed: 1, noframes: 1, noscript: 1, plaintext: 1 };
  // A coloured or resized piece of a hand-edited text: a span with a style of those two and nothing else.
  function deckPieceStyle(el) {
    var style = el.style;
    return !!style && style.length > 0 && Array.prototype.every.call(style, function (p) { return p === 'color' || p === 'font-size'; });
  }
  // Of a style attribute, what such a piece may keep.
  function deckPieceCss(style) {
    return String(style).split(';').map(function (part) {
      var found = /^\s*(color|font-size)\s*:\s*(#[0-9a-f]{3,8}|rgba?\([0-9., ]{1,40}\)|[0-9]{1,3}(?:\.[0-9]{1,3})?px)\s*$/i.exec(part);
      return found ? found[1].toLowerCase() + ': ' + found[2] : '';
    }).filter(Boolean).join('; ');
  }
  function deckCleanClass(raw) {
    var c = String(raw || '').replace(/\s+/g, ' ').trim();
    return /^[A-Za-z0-9_ -]{1,120}$/.test(c) ? c : '';
  }
  function deckPlain(node) {
    if (DECK_RAW_TEXT[node.localName]) return false;
    var allowSpanClass = deckOwnWords(node);
    for (var c = node.firstChild; c; c = c.nextSibling) {
      if (c.nodeType === 3) { if (String(c.nodeValue).indexOf('{{') >= 0) return false; continue; }
      if (c.nodeType === 8) continue;
      if (c.nodeType !== 1) return false;
      var cls = allowSpanClass && c.localName === 'span' ? deckCleanClass(c.getAttribute('class')) : '';
      var piece = c.localName === 'span' && (deckPieceStyle(c) || cls !== '');
      if (!piece && !DECK_INLINE[c.localName]) return false;
      for (var i = 0; i < c.attributes.length; i += 1) {
        var an = c.attributes[i].name;
        if (an === 'data-dc-tpl') continue;
        if (piece && an === 'class' && cls !== '') continue;
        if (piece && an === 'style' && deckPieceStyle(c)) continue;
        return false;
      }
      if (!deckPlain(c)) return false;
    }
    return true;
  }
  function deckWords(node) { return String(node.textContent || '').replace(/\s+/g, ' ').trim(); }
  function deckOwnWords(node) {
    return Array.prototype.some.call(node.childNodes, function (c) { return c.nodeType === 3 && String(c.nodeValue).trim() !== ''; });
  }
  function deckEditable(el) {
    var source = deckSourceOf(el);
    return !!source && deckPlain(source) && deckWords(source) !== '';
  }
  function deckSlide() {
    var el = document.getElementById('dc-root');
    for (var depth = 0; el && depth < 6; depth += 1) {
      var kids = Array.prototype.filter.call(el.children, function (child) { return !/^(STYLE|SCRIPT|LINK|META|TEMPLATE|TITLE)$/.test(child.tagName) && !domOurs(child); });
      if (kids.length !== 1) break;
      el = kids[0];
    }
    return el;
  }
  // The outermost plain text around a node: a click on a bold word edits the whole line.
  function deckTextAt(node) {
    var slide = deckSlide();
    var el = node && node.nodeType === 1 ? node : node && node.parentElement;
    el = el && el.closest ? el.closest('[data-dc-tpl]') : null;
    var found = null;
    for (; el && el !== slide && el !== document.body; el = el.parentElement) {
      if (deckNumber(el) === null) break;
      if (deckEditable(el)) found = el; else if (found) break;
    }
    return found;
  }
  // Blocks: the elements named with data-block; without any, the slide's own positioned children of 4% or more of it.
  function deckBlocks() {
    var slide = deckSlide();
    if (!slide) return [];
    var named = slide.querySelectorAll('[data-block]');
    if (named.length) return Array.prototype.slice.call(named);
    var box = slide.getBoundingClientRect();
    return Array.prototype.filter.call(slide.children, function (child) {
      if (deckNumber(child) === null || domOurs(child)) return false;
      var r = child.getBoundingClientRect();
      return getComputedStyle(child).position !== 'static' && r.width >= box.width * 0.04 && r.height >= box.height * 0.04;
    });
  }
  function deckBlockAt(node) {
    var blocks = deckBlocks();
    for (var el = node && node.nodeType === 1 ? node : node && node.parentElement; el; el = el.parentElement) {
      if (blocks.indexOf(el) >= 0) return el;
    }
    return null;
  }
  function deckName(el) {
    var named = el.getAttribute('data-block');
    if (named) return named.slice(0, 120);
    var words = deckWords(el);
    return (words || String(el.localName)).slice(0, 60);
  }
  function deckFree(el) { return el.hasAttribute('data-free') || el.hasAttribute('data-block-free'); }
  function deckMovable(el) {
    var source = deckSourceOf(el);
    return !!source && String(source.getAttribute('style') || '').indexOf('{{') < 0;
  }
  function deckShift(el) {
    var parts = String(getComputedStyle(el).translate || '').split(/\s+/).map(parseFloat);
    return { x: isFinite(parts[0]) ? parts[0] : 0, y: isFinite(parts[1]) ? parts[1] : 0 };
  }
  // What the template says the element is (its name, then the engine's contentKey hash of its style attribute and its
  // words): the host sends it back as `was` of a style, move or reset, and the runtime finds the same element by it
  // (deckpatch.go deckFingerprint).
  function deckFingerprint(el) {
    var source = deckSourceOf(el);
    if (!source) return '';
    var text = source.localName === 'template' ? '' : String(source.textContent || '');
    var s = (source.getAttribute('style') || '') + '\n' + text.replace(/[\t\n\f\r ]+/g, ' ').trim();
    var h = 5381;
    for (var i = 0; i < s.length; i += 1) h = (h << 5) + h + s.charCodeAt(i) | 0;
    return source.localName + ':' + (h >>> 0).toString(36);
  }
  // A block inside a size container of its own (narrower than the board) moves in px: cqw there is the container's.
  function deckInContainer(el) {
    for (var node = el.parentElement; node && node !== document.documentElement; node = node.parentElement) {
      var type = getComputedStyle(node).containerType;
      if (type && type !== 'normal' && Math.abs(node.getBoundingClientRect().width - innerWidth) > 1) return true;
    }
    return false;
  }
  function deckSame(n) { return Array.prototype.slice.call(document.querySelectorAll('[data-dc-tpl="' + n + '"]')); }
  function deckClean(markup) {
    return String(markup).slice(0, DECK_HTML_MAX).replace(/<\/?([a-zA-Z][a-zA-Z0-9-]*)\b[^>]*>/g, function (tag, name) {
      var lower = name.toLowerCase();
      if (lower === 'span') {
        if (tag.charAt(1) === '/') return '</span>';
        var style = /\sstyle="([^"]*)"/i.exec(tag);
        var cls = /\sclass="([^"]*)"/i.exec(tag);
        var keptStyle = style ? deckPieceCss(style[1]) : '';
        var keptCls = cls ? deckCleanClass(cls[1]) : '';
        return '<span' + (keptCls ? ' class="' + keptCls + '"' : '') + (keptStyle ? ' style="' + keptStyle + '"' : '') + '>';
      }
      if (!DECK_INLINE[lower]) return '';
      if (lower === 'br') return '<br>';
      return tag.charAt(1) === '/' ? '</' + lower + '>' : '<' + lower + '>';
    });
  }
  function deckStepOf(el) {
    var n = Math.floor(Number(el.getAttribute('data-step')));
    return isFinite(n) && n > 0 ? Math.min(n, 200) : 0;
  }
  function deckStepValues() {
    var seen = Object.create(null);
    var list = [];
    Array.prototype.forEach.call(document.querySelectorAll('#dc-root [data-step]'), function (el) {
      var n = deckStepOf(el);
      if (!n) return;
      if (!seen[n]) { seen[n] = true; list.push(n); }
    });
    list.sort(function (a, b) { return a - b; });
    return list;
  }
  function deckSteps() {
    return deckStepValues().length;
  }
  function deckTransition() {
    var el = document.querySelector('#dc-root [data-transition]') || document.querySelector('[data-transition]');
    var val = el ? String(el.getAttribute('data-transition') || '').trim().toLowerCase() : '';
    return /^(fade|slide|zoom|lift|none)$/.test(val) ? val : '';
  }
  // The recorder, an edit and a preloaded slide are independent reasons for holding the same clock.
  // A clip stopped by the person must stay stopped. A presentation's autoplay clip starts over only
  // on a new entry or reveal, never on a second ready message or on resuming the recording.
  function motionHeld() {
    return !!(hand || deckEditing || deckAway || deckPaused);
  }
  function syncVideo(video) {
    if (script.getAttribute('data-video') === '1' || window.tkVideo) return;
    var behind = deckOn && deckStep !== null && video.closest('[data-step]:not([data-step-on])');
    var wait = heldVideos.get(video);
    var source = video.currentSrc || video.src;
    if (wait && wait.source && source && wait.source !== source) {
      heldVideos.delete(video);
      wait = null;
    }
    if (motionHeld() || behind) {
      var restart = video.autoplay && (behind || (deckAway && deckMode !== 'edit'));
      if (restart || !video.paused || wait) {
        heldVideos.set(video, { source: source, restart: !!(restart || (wait && wait.restart)) });
        if (!video.paused) video.pause();
      }
      return;
    }
    if (!wait) return;
    heldVideos.delete(video);
    if (wait.restart) {
      try { video.currentTime = 0; } catch (e) {}
    }
    if (video.paused && (!video.ended || wait.restart)) {
      var playing = video.play();
      if (playing) playing.catch(function () {});
    }
  }
  function syncBoardMotion() {
    holdMotion(motionHeld());
    document.querySelectorAll('video').forEach(syncVideo);
  }
  // Also catch a late autoplay after metadata arrives while the slide is still out of sight.
  document.addEventListener('play', function (event) {
    if (event.target.tagName === 'VIDEO' && (deckOn || motionHeld())) syncVideo(event.target);
  }, true);
  function deckLive(on, paused) {
    var entering = on && deckAway;
    deckAway = !on;
    deckPaused = on && paused;
    if (entering && deckOn && deckMode !== 'edit' && document.getAnimations) {
      document.getAnimations().forEach(function (anim) {
        if (/^tk-m-/.test(anim.animationName) && anim.playState !== 'paused') anim.currentTime = 0;
      });
    }
    syncBoardMotion();
    setQuiet(!on);
  }
  function deckApplySteps() {
    var vals = deckStepValues();
    var limit = deckStep === null ? Infinity : (deckStep <= 0 ? 0 : (vals[Math.min(deckStep, vals.length) - 1] || 0));
    Array.prototype.forEach.call(document.querySelectorAll('#dc-root [data-step]'), function (el) {
      // A child marked 7 inside a card marked 240 starts when the card appears, not while hidden.
      var on = deckStepOf(el) <= limit && !el.parentElement.closest('#dc-root [data-step]:not([data-step-on])');
      if (on && !el.hasAttribute('data-step-on')) el.setAttribute('data-step-on', '');
      if (!on && el.hasAttribute('data-step-on')) el.removeAttribute('data-step-on');
    });
    syncBoardMotion();
  }
  function deckMark() {
    var marked = document.querySelectorAll('[data-tk-deck-text]');
    Array.prototype.forEach.call(marked, function (el) { if (!deckOn || deckMode !== 'edit' || !deckEditable(el)) el.removeAttribute('data-tk-deck-text'); });
    if (!deckOn || deckMode !== 'edit') return;
    Array.prototype.forEach.call(document.querySelectorAll('#dc-root [data-dc-tpl]'), function (el) {
      if (!el.hasAttribute('data-tk-deck-text') && deckEditable(el)) el.setAttribute('data-tk-deck-text', '');
    });
  }
  // The board is drawn when the engine has put something in #dc-root, its fonts are in, every picture (an <img> and a
  // background) is decoded and a video has its first frame, then two frames later, when it is on the screen: the host
  // shows the slide only then, not a blank page while it loads.
  var deckDrawnTurn = 0;
  function deckWaitPicture(url) {
    return new Promise(function (done) {
      var img = new Image();
      img.onload = img.onerror = function () { done(); };
      img.src = url;
      if (img.decode) img.decode().then(done, done);
    });
  }
  function deckDrawn() {
    var root = document.getElementById('dc-root') || document.body;
    if (!root || root.children.length === 0) return null;
    return boardDrawn(root);
  }
  function boardDrawn(root) {
    var waits = [];
    if (document.fonts && document.fonts.ready) waits.push(document.fonts.ready);
    Array.prototype.forEach.call(root.querySelectorAll('img'), function (img) {
      if (img.getAttribute('loading') === 'lazy') img.setAttribute('loading', 'eager');
      if (img.complete && img.naturalWidth > 0) return;
      waits.push(new Promise(function (done) {
        img.addEventListener('load', function () { done(); }, { once: true });
        img.addEventListener('error', function () { done(); }, { once: true });
        if (img.complete) done();
      }));
    });
    Array.prototype.forEach.call(root.querySelectorAll('video'), function (video) {
      if (video.readyState >= 2) return;
      waits.push(new Promise(function (done) {
        video.addEventListener('loadeddata', function () { done(); }, { once: true });
        video.addEventListener('error', function () { done(); }, { once: true });
      }));
    });
    var seen = {};
    var all = root.querySelectorAll('*');
    for (var i = 0; i < all.length && i < 600; i++) {
      var bg = getComputedStyle(all[i]).backgroundImage;
      if (!bg || bg === 'none') continue;
      bg.replace(/url\(["']?([^"')]+)["']?\)/g, function (_, url) {
        if (!seen[url]) { seen[url] = true; waits.push(deckWaitPicture(url)); }
        return '';
      });
    }
    var allSettled = Promise.race([
      Promise.all(waits),
      new Promise(function (done) { setTimeout(done, 1200); }),
    ]);
    return allSettled.then(function () {
      return new Promise(function (done) {
        var settled = false;
        var finish = function () {
          if (settled) return;
          settled = true;
          clearTimeout(fallback);
          done();
        };
        // Hidden prewarmed iframes throttle rAF in Chromium/Safari; cap the wait so tk:deck-ready always fires.
        var fallback = setTimeout(finish, 150);
        requestAnimationFrame(function () { requestAnimationFrame(finish); });
      });
    });
  }
  function deckTellReady() {
    var message = { type: 'tk:deck-ready', w: innerWidth, h: innerHeight, steps: deckSteps() };
    var tr = deckTransition();
    if (tr) message.transition = tr;
    var signature = JSON.stringify(message);
    if (signature === deckReady) return;
    var drawn = deckDrawn();
    // Nothing drawn yet: the engine's first render is on its way, and its change calls deckRefresh again.
    if (drawn === null) return;
    var turn = ++deckDrawnTurn;
    drawn.then(function () {
      if (deckOn && turn === deckDrawnTurn) {
        deckReady = signature;
        tellDeck(message);
      }
    });
  }
  // The engine draws again on every change of the board: marks and steps are put back, the size and steps told again.
  function deckRefresh() {
    deckTimer = 0;
    if (!deckOn) return;
    deckApplySteps();
    deckMark();
    deckTellReady();
    deckVisualSync();
  }
  function deckSoon() { if (!deckTimer) deckTimer = setTimeout(deckRefresh, 120); }
  function deckStyle() {
    var css = 'html[data-tk-deck="edit"] [data-tk-deck-text]{cursor:text}'
      + '[data-tk-deck-pick]{outline:2px solid rgba(123,97,255,.9) !important;outline-offset:-2px}'
      + 'html[data-tk-deck="edit"] [data-free],html[data-tk-deck="edit"] [data-block-free]{cursor:grab}'
      + 'html[data-tk-deck-drag] *{cursor:grabbing !important;user-select:none !important}'
      + '[data-tk-deck-text][contenteditable="true"]{outline:none;-webkit-user-modify:read-write}'
      + '[data-tk-deck-text][contenteditable="true"]:focus{background:rgba(123,97,255,.07);box-shadow:0 0 0 .5cqw rgba(123,97,255,.07);border-radius:.4cqw}';
    if (deckStep !== null) css += '[data-step]:not([data-step-on]){opacity:0 !important;visibility:hidden !important;pointer-events:none !important;animation:none !important;transition:opacity 240ms ease,visibility 0s linear 240ms}'
      + '[data-step][data-step-on]{visibility:visible;transition:opacity 360ms cubic-bezier(.16,1,.3,1)}';
    if (deckMode !== 'edit' || deckStep !== null) {
      css += '@keyframes tk-m-rise{from{opacity:0;transform:translateY(16px)}to{opacity:1;transform:none}}'
        + '@keyframes tk-m-fade{from{opacity:0}to{opacity:1}}'
        + '@keyframes tk-m-scale{from{opacity:0;transform:scale(.94)}to{opacity:1;transform:none}}'
        + '@keyframes tk-m-left{from{opacity:0;transform:translateX(-22px)}to{opacity:1;transform:none}}'
        + '@keyframes tk-m-right{from{opacity:0;transform:translateX(22px)}to{opacity:1;transform:none}}'
        + '@keyframes tk-m-zoom{from{opacity:0;transform:scale(.86)}to{opacity:1;transform:none}}'
        + '@keyframes tk-m-blur{from{opacity:0;filter:blur(8px);transform:translateY(6px)}to{opacity:1;filter:none;transform:none}}'
        + '[data-step][data-step-on][data-motion="rise"]{animation:tk-m-rise 500ms cubic-bezier(.16,1,.3,1) both}'
        + '[data-step][data-step-on][data-motion="fade"]{animation:tk-m-fade 420ms ease both}'
        + '[data-step][data-step-on][data-motion="scale"]{animation:tk-m-scale 480ms cubic-bezier(.16,1,.3,1) both}'
        + '[data-step][data-step-on][data-motion="left"]{animation:tk-m-left 480ms cubic-bezier(.16,1,.3,1) both}'
        + '[data-step][data-step-on][data-motion="right"]{animation:tk-m-right 480ms cubic-bezier(.16,1,.3,1) both}'
        + '[data-step][data-step-on][data-motion="zoom"]{animation:tk-m-zoom 480ms cubic-bezier(.16,1,.3,1) both}'
        + '[data-step][data-step-on][data-motion="blur"]{animation:tk-m-blur 520ms cubic-bezier(.16,1,.3,1) both}'
        + '@media (prefers-reduced-motion:reduce){[data-motion],[data-step]{animation:none !important;transition:none !important}[data-motion]:not([data-step]){opacity:1 !important}}';
    }
    if (deckMode !== 'edit') {
      css += '[data-motion="rise"]:not([data-step]){animation:tk-m-rise 520ms cubic-bezier(.16,1,.3,1) both}'
        + '[data-motion="fade"]:not([data-step]){animation:tk-m-fade 460ms ease both}'
        + '[data-motion="scale"]:not([data-step]){animation:tk-m-scale 520ms cubic-bezier(.16,1,.3,1) both}'
        + '[data-motion="left"]:not([data-step]){animation:tk-m-left 520ms cubic-bezier(.16,1,.3,1) both}'
        + '[data-motion="right"]:not([data-step]){animation:tk-m-right 520ms cubic-bezier(.16,1,.3,1) both}'
        + '[data-motion="zoom"]:not([data-step]){animation:tk-m-zoom 520ms cubic-bezier(.16,1,.3,1) both}'
        + '[data-motion="blur"]:not([data-step]){animation:tk-m-blur 560ms cubic-bezier(.16,1,.3,1) both}'
        + 'html,body{cursor:default}';
    }
    if (deckMode !== 'edit' || deckStep !== null) {
      // The shorthand above also sets delay. Match its specificity and set the stagger last.
      [110, 220, 330].forEach(function (ms, i) {
        css += '[data-tk-deck] [data-motion][data-delay="' + (i + 1) + '"]{animation-delay:' + ms + 'ms}';
      });
      var still = '{animation:none !important;transition:none !important;opacity:1 !important;visibility:visible !important;pointer-events:auto !important}';
      css += '@media print{html[data-tk-deck] :is([data-motion],[data-step])' + still + '}'
        + 'html[data-tk-print] :is([data-motion],[data-step])' + still;
    }
    if (!deckCss) {
      deckCss = document.createElement('style');
      deckCss.setAttribute('data-tk-library-mark', '');
      document.documentElement.appendChild(deckCss);
    }
    if (deckCss.textContent !== css) deckCss.textContent = css;
  }
  function deckSet(on, mode) {
    if (!on) {
      deckLeave(true);
      deckEnd(null, true);
      deckPressEnd();
      deckVisualEnd(false);
      deckOn = false;
      if (deckAway) setQuiet(false);
      deckAway = deckPaused = false;
      deckStep = null;
      deckPointer = false;
      deckReady = '';
      deckHovered = undefined;
      if (deckObserver) { deckObserver.disconnect(); deckObserver = null; }
      if (deckCss) { deckCss.remove(); deckCss = null; }
      document.documentElement.removeAttribute('data-tk-deck');
      deckApplySteps();
      deckMark();
      return;
    }
    if (!deckOn || deckMode !== mode) { deckLeave(true); deckStep = mode === 'edit' ? null : 0; }
    if (hand) handEnd(false);
    deckOn = true;
    deckMode = mode;
    document.documentElement.setAttribute('data-tk-deck', mode);
    deckStyle();
    if (!deckObserver && window.MutationObserver) {
      deckObserver = new MutationObserver(function (records) {
        if (records.some(function (record) { return !domOurs(record.target); })) deckSoon();
      });
      deckObserver.observe(document.documentElement, { childList: true, subtree: true });
    }
    deckReady = '';
    deckRefresh();
  }
  // Editing a text in place.
  function deckEdit(el, x, y) {
    if (deckEditing && deckEditing.el === el) return;
    deckLeave(false);
    deckVisualEnd(false);
    var n = deckNumber(el);
    el.setAttribute('data-tk-deck-text', '');
    el.setAttribute('contenteditable', 'true');
    el.setAttribute('spellcheck', 'false');
    deckEditing = { el: el, tpl: n, textKey: deckTextKey(el), was: deckClean(el.innerHTML), raw: el.innerHTML, cancel: false };
    syncBoardMotion();
    el.focus({ preventScroll: true });
    var range = typeof x === 'number' && document.caretRangeFromPoint ? document.caretRangeFromPoint(x, y) : null;
    var selection = getSelection();
    if (selection) {
      if (!range || !el.contains(range.startContainer)) { range = document.createRange(); range.selectNodeContents(el); range.collapse(false); }
      selection.removeAllRanges();
      selection.addRange(range);
    }
    deckTellSelect();
  }
  function deckTellSelect() {
    if (!deckEditing) return;
    var el = deckEditing.el;
    var size = parseFloat(getComputedStyle(el).fontSize) || 0;
    var title = /^h[1-3]$/.test(el.localName) || size >= innerWidth * 0.025;
    var block = deckBlockAt(el);
    var label = block && block.getAttribute('data-block') ? deckName(block) : deckName(el);
    tellDeck({ type: 'tk:deck-select', tpl: deckEditing.tpl, label: label, kind: title ? 'title' : 'text', size: deckRound(size), rect: deckRect(el),
      was: deckFingerprint(el), tag: String(el.localName).slice(0, 32), text: String(el.innerText || el.textContent || '').replace(/\s+/g, ' ').trim().slice(0, 400) });
  }
  function deckCommit() {
    if (!deckEditing || deckEditing.cancel) return;
    var html = deckClean(deckEditing.el.innerHTML);
    if (html === deckEditing.was) return;
    tellDeck({ type: 'tk:deck-text', tpl: deckEditing.tpl, textKey: deckEditing.textKey, was: deckEditing.was, html: html });
    deckEditing.was = html;
  }
  function deckLeave(cancel) {
    if (!deckEditing) return;
    var editing = deckEditing;
    if (cancel) { editing.cancel = true; editing.el.innerHTML = editing.raw; } else deckCommit();
    deckEditing = null;
    editing.el.removeAttribute('contenteditable');
    editing.el.removeAttribute('spellcheck');
    if (document.activeElement === editing.el) editing.el.blur();
    tellDeck({ type: 'tk:deck-deselect' });
    syncBoardMotion();
  }
  // Leaving the frame (a button of the host's toolbar) saves the text so far and keeps the edit: the person comes back to
  // it. Focus moved inside the board ends it; so does the host (`tk:deck-done`).
  document.addEventListener('focusout', function (event) {
    if (!deckEditing || event.target !== deckEditing.el) return;
    var editing = deckEditing;
    setTimeout(function () {
      if (deckEditing !== editing) return;
      if (document.hasFocus()) deckLeave(false); else deckCommit();
    }, 0);
  }, true);
  var deckSelectFrame = 0;
  document.addEventListener('input', function (event) {
    if (!deckEditing || event.target !== deckEditing.el || deckSelectFrame) return;
    deckSelectFrame = requestAnimationFrame(function () { deckSelectFrame = 0; deckTellSelect(); });
  }, true);
  document.addEventListener('paste', function (event) {
    if (!deckEditing || !deckEditing.el.contains(event.target)) return;
    event.preventDefault();
    var text = event.clipboardData ? event.clipboardData.getData('text/plain') : '';
    document.execCommand('insertText', false, text.replace(/\s+/g, ' '));
  }, true);
  document.addEventListener('keydown', function (event) {
    if (!deckEditing || !deckEditing.el.contains(event.target)) return;
    if (event.key === 'Escape') { event.preventDefault(); event.stopPropagation(); deckLeave(true); }
    else if (event.key === 'Enter' && !event.shiftKey) { event.preventDefault(); deckLeave(false); }
  }, true);
  // The block under the pointer.
  function deckHover(block) {
    var n = block ? deckNumber(block) : null;
    var rect = block ? deckRect(block) : null;
    var signature = n === null ? 'none' : n + ':' + rect.join(',');
    if (signature === deckHovered) return;
    deckHovered = signature;
    if (n === null) { tellDeck({ type: 'tk:deck-hover', tpl: null, name: '', rect: null, moved: false, movable: false, was: '', px: false, tx: 0, ty: 0 }); return; }
    var shift = deckShift(block);
    tellDeck({ type: 'tk:deck-hover', tpl: n, name: deckName(block), rect: rect, moved: shift.x !== 0 || shift.y !== 0, movable: deckMovable(block),
      was: deckFingerprint(block), px: deckInContainer(block), tx: deckRound(shift.x), ty: deckRound(shift.y) });
  }
  // Dragging a free block: pointer px become the block's translate, snapped to the slide's centre and 7% field.
  function deckDragStart(block, event) {
    var slide = deckSlide();
    var box = slide ? slide.getBoundingClientRect() : { left: 0, top: 0, width: innerWidth, height: innerHeight };
    var r = block.getBoundingClientRect();
    var base = deckShift(block);
    deckDrag = { el: block, tpl: deckNumber(block), was: deckFingerprint(block), px: deckInContainer(block), id: event.pointerId, sx: event.clientX, sy: event.clientY, base: base, live: false,
      r: { x: r.left - box.left, y: r.top - box.top, w: r.width, h: r.height }, box: box, x: base.x, y: base.y, frame: 0, guides: [] };
  }
  function deckDragTo(event) {
    var d = deckDrag;
    var dx = event.clientX - d.sx;
    var dy = event.clientY - d.sy;
    if (!d.live) {
      if (Math.abs(dx) + Math.abs(dy) < DECK_DRAG_SLOP) return;
      d.live = true;
      deckLeave(false);
      document.documentElement.setAttribute('data-tk-deck-drag', '');
    }
    var W = d.box.width;
    var H = d.box.height;
    var guides = [];
    var cx = d.r.x + d.r.w / 2 + dx;
    var cy = d.r.y + d.r.h / 2 + dy;
    var lx = d.r.x + dx;
    if (Math.abs(cx - W / 2) < DECK_SNAP) { dx += W / 2 - cx; guides.push({ v: 1, at: deckRound(d.box.left + scrollX + W / 2) }); }
    else if (Math.abs(lx - W * DECK_FIELD) < DECK_SNAP) { dx += W * DECK_FIELD - lx; guides.push({ v: 1, at: deckRound(d.box.left + scrollX + W * DECK_FIELD) }); }
    if (Math.abs(cy - H / 2) < DECK_SNAP) { dy += H / 2 - cy; guides.push({ v: 0, at: deckRound(d.box.top + scrollY + H / 2) }); }
    d.x = deckRound(d.base.x + dx);
    d.y = deckRound(d.base.y + dy);
    d.guides = guides;
    deckSame(d.tpl).forEach(function (el) { el.style.setProperty('translate', d.x + 'px ' + d.y + 'px'); });
    if (!d.frame) {
      d.frame = requestAnimationFrame(function () {
        d.frame = 0;
        if (deckDrag === d) tellDeck({ type: 'tk:deck-drag', tpl: d.tpl, x: d.x, y: d.y, guides: d.guides, end: false, was: d.was, px: d.px });
      });
    }
  }
  function deckEnd(event, quiet) {
    var d = deckDrag;
    if (!d) return;
    deckDrag = null;
    if (d.frame) cancelAnimationFrame(d.frame);
    document.documentElement.removeAttribute('data-tk-deck-drag');
    if (!d.live) return;
    deckSwallowClick = realDate() + 400;
    if (quiet) return;
    tellDeck({ type: 'tk:deck-drag', tpl: d.tpl, x: d.x, y: d.y, guides: [], end: true, was: d.was, px: d.px });
    deckHovered = undefined;
    deckHover(d.el);
  }
  // A touch held on the slide: the ring, then the pick of that place; a short tap on a text opens its editing.
  function deckPressEnd() {
    if (!deckPress) return;
    clearTimeout(deckPress.ring);
    clearTimeout(deckPress.open);
    if (deckPress.ringing) tellDeck({ type: 'tk:deck-press', x: deckPress.x, y: deckPress.y, phase: 'cancel' });
    deckPress = null;
  }
  function deckPick(el, x, y) {
    var box = el.getBoundingClientRect();
    var message = {
      type: 'tk:picked', pick: rememberPicked(el), look: readLook(el), selector: pickSelector(el), tag: String(el.tagName).toLowerCase(),
      hl: hlOf(el), tpl: hlTpl(el), fp: hlPrint(el),
      text: String(el.innerText || el.textContent || '').replace(/\s+/g, ' ').trim().slice(0, 120),
      rect: { x: Math.round(box.left), y: Math.round(box.top), width: Math.round(box.width), height: Math.round(box.height) },
      outerHTML: String(el.outerHTML || '').slice(0, 2048), component: null, url: location.href, viewport: { w: innerWidth, h: innerHeight },
      point: [deckRound(x + scrollX), deckRound(y + scrollY)]
    };
    genTell(message, el);
    tellDeck(message);
  }
  window.addEventListener('pointerdown', function (event) {
    if (!deckOn || picking || !event.isPrimary) return;
    if (deckPointer) tellDeck({ type: 'tk:deck-pointer', x: deckRound(event.clientX + scrollX), y: deckRound(event.clientY + scrollY), down: true });
    deckPressEnd();
    if (event.pointerType !== 'mouse' && (deckMode === 'edit' || deckMode === 'guest')) {
      var target = pickTarget(event);
      var press = { x: event.clientX, y: event.clientY, el: target, ringing: false, held: false };
      press.ring = setTimeout(function () {
        if (deckPress !== press) return;
        press.ringing = true;
        tellDeck({ type: 'tk:deck-press', x: deckRound(press.x + scrollX), y: deckRound(press.y + scrollY), phase: 'ring' });
      }, DECK_RING_MS);
      press.open = setTimeout(function () {
        if (deckPress !== press) return;
        press.held = true;
        press.ringing = false;
        deckPress = null;
        deckSwallowClick = realDate() + 900;
        try { if (navigator.vibrate) navigator.vibrate(12); } catch (e) {}
        deckLeave(false);
        if (pickable(press.el)) deckPick(press.el, press.x, press.y);
      }, DECK_OPEN_MS);
      deckPress = press;
      return;
    }
    if (deckMode !== 'edit' || event.button !== 0) return;
    var block = deckBlockAt(pickTarget(event));
    if (block && deckFree(block) && deckMovable(block) && !(deckEditing && deckEditing.el.contains(event.target))) deckDragStart(block, event);
  }, true);
  window.addEventListener('pointermove', function (event) {
    if (!deckOn) return;
    if (deckPointer && event.isPrimary) {
      var now = realDate();
      if (now - deckPointerAt >= 33) {
        deckPointerAt = now;
        tellDeck({ type: 'tk:deck-pointer', x: deckRound(event.clientX + scrollX), y: deckRound(event.clientY + scrollY), down: event.buttons > 0 });
      }
    }
    if (deckPress && Math.hypot(event.clientX - deckPress.x, event.clientY - deckPress.y) > DECK_PRESS_SLOP) deckPressEnd();
    if (deckDrag && event.pointerId === deckDrag.id) { deckDragTo(event); event.preventDefault(); return; }
    if (deckMode === 'edit' && event.pointerType === 'mouse' && !picking) deckHover(deckBlockAt(pickTarget(event)));
  }, true);
  window.addEventListener('pointerup', function (event) {
    if (!deckOn) return;
    if (deckPointer && event.isPrimary) tellDeck({ type: 'tk:deck-pointer', x: deckRound(event.clientX + scrollX), y: deckRound(event.clientY + scrollY), down: false });
    var press = deckPress;
    if (press) {
      deckPressEnd();
      var text = deckMode === 'edit' && !press.held ? deckTextAt(press.el) : null;
      if (text) {
        tellDeck({ type: 'tk:deck-tap', x: deckRound(press.x + scrollX), y: deckRound(press.y + scrollY), text: deckWords(text).slice(0, 400) });
      }
    }
    if (deckDrag && event.pointerId === deckDrag.id) deckEnd(event, false);
  }, true);
  window.addEventListener('pointercancel', function () { deckPressEnd(); deckEnd(null, false); }, true);
  window.addEventListener('scroll', deckPressEnd, true);
  window.addEventListener('mouseout', function (event) { if (!event.relatedTarget && deckOn && deckMode === 'edit' && !deckDrag) deckHover(null); });
  window.addEventListener('contextmenu', function (event) {
    if (deckOn && (deckPress || realDate() < deckSwallowClick)) event.preventDefault();
  }, true);
  window.addEventListener('click', function (event) {
    if (!deckOn || picking) return;
    if (realDate() < deckSwallowClick) {
      deckSwallowClick = 0;
      event.preventDefault();
      event.stopPropagation();
      return;
    }
    if (deckMode !== 'edit') return;
    var target = pickTarget(event);
    if (deckEditing && deckEditing.el.contains(target)) return;
    var text = deckTextAt(target);
    if (text) {
      event.preventDefault();
      deckEdit(text, event.clientX, event.clientY);
      return;
    }
    deckLeave(false);
    var visual = deckVisualAt(target);
    if (visual) { deckVisualSelect(visual); return; }
    deckVisualEnd(true);
    var el = target && target.closest ? target.closest('[data-dc-tpl]') : null;
    var source = el && deckOwnWords(el) ? deckSourceOf(el) : null;
    if (source && String(source.textContent).indexOf('{{') >= 0) tellDeck({ type: 'tk:deck-dynamic', tpl: deckNumber(el) });
  }, true);
  // The deck's keys go to the host (show, record, comment, full screen, the slides), unless a text is being typed.
  window.addEventListener('keydown', function (event) {
    if (!deckOn || picking || event.defaultPrevented || event.metaKey || event.ctrlKey || event.altKey) return;
    var target = event.target;
    if (target && (target.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(target.tagName || ''))) return;
    var key = DECK_KEYS[event.code];
    if (!key) return;
    if (key === 'Space' || key === 'ArrowLeft' || key === 'ArrowRight') event.preventDefault();
    tellDeck({ type: 'tk:key', key: key });
  });
  window.addEventListener('message', function (event) {
    var data = event.data;
    if (!parentWin || event.source !== parentWin || event.origin !== hostOrigin || !data || typeof data !== 'object' || typeof data.type !== 'string') return;
    if (data.type === 'tk:deck' && typeof data.on === 'boolean') {
      deckSet(data.on, DECK_MODES[data.mode] ? data.mode : 'edit');
      return;
    }
    if (data.type === 'tk:deck-live' && typeof data.on === 'boolean') {
      deckLive(data.on, data.paused === true);
      return;
    }
    if (!deckOn) return;
    if (data.type === 'tk:deck-step' && (data.n === null || (typeof data.n === 'number' && isFinite(data.n)))) {
      deckStep = data.n === null ? null : Math.max(0, Math.floor(data.n));
      deckStyle();
      deckApplySteps();
    }
    if (data.type === 'tk:deck-hit' && typeof data.req === 'number' && typeof data.x === 'number' && typeof data.y === 'number') {
      var hit = document.elementFromPoint(data.x - scrollX, data.y - scrollY);
      var block = hit ? deckBlockAt(hit) : null;
      var near = block || (hit && hit.closest ? hit.closest('[data-dc-tpl]') : null);
      tellDeck({ type: 'tk:deck-hit', req: data.req, label: near ? deckName(near) : '', tpl: near ? deckNumber(near) : null });
    }
    if (data.type === 'tk:deck-style' && typeof data.tpl === 'number' && typeof data.prop === 'string' && /^(--[\w-]{1,60}|-?[a-z][a-z-]{0,60})$/.test(data.prop)) {
      var value = data.value;
      if (value !== null && (typeof value !== 'string' || value.length > 300 || /[;{}<>]/.test(value))) return;
      deckSame(data.tpl).forEach(function (el) { if (value === null) el.style.removeProperty(data.prop); else el.style.setProperty(data.prop, value); });
      if (deckEditing && deckEditing.tpl === data.tpl) requestAnimationFrame(deckTellSelect);
    }
    if (data.type === 'tk:deck-move' && typeof data.tpl === 'number' && typeof data.x === 'number' && typeof data.y === 'number' && isFinite(data.x) && isFinite(data.y)) {
      var x = deckRound(data.x);
      var y = deckRound(data.y);
      deckSame(data.tpl).forEach(function (el) {
        if (x === 0 && y === 0) el.style.removeProperty('translate'); else el.style.setProperty('translate', x + 'px ' + y + 'px');
      });
    }
    if (data.type === 'tk:deck-pointer' && typeof data.on === 'boolean') deckPointer = data.on;
    if (data.type === 'tk:deck-done') deckLeave(false);
  });
  // The person's own hand on a board of a design, as its host asks: `tk:menu-mode {on}` takes the
  // right click (a two-finger press) and answers `tk:menu {x, y, label}`; `tk:pick-at {x, y}` picks the block at a point
  // as a click of the pick does. `tk:hand {rect, selector, caret}` takes hold of the picked block while the host's card is
  // open: a plain text is edited right where it stands (the next press puts the caret), and the board says
  // `tk:hand-state {on, tpl, fp, editable, dynamic, changed, selected, size}`. `tk:hand-cmd {cmd}` and
  // `tk:hand-wrap {prop, value}` change the selected words, `tk:hand-revert` gives the words back, `tk:hand-end {save,
  // style}` lets go: saved, it answers `tk:hand-save {tpl, fp, was, html}`, which the host writes into the source
  // (deckpatch.go); else the words are as they were. A press away is `tk:hand-away`, Esc and Enter `tk:hand-key {key}`.
  // `tk:text-mode {on}` lets a double click on a plain text pick it with the caret there (`tk:hand-pick {x, y}`);
  // `tk:text-dynamic` says a text is filled in by the board's code.
  var handMenu = false;
  var handArmed = false;
  var hand = null;
  var handCss = null;
  var handTold = '';
  var handPressedIn = false;
  var HAND_CMDS = { bold: 1, italic: 1, underline: 1, strikeThrough: 1 };
  var HAND_STYLES = { color: 1, 'font-size': 1, 'font-weight': 1, 'font-style': 1, 'text-decoration-line': 1, background: 1, 'border-radius': 1, opacity: 1 };
  var HAND_VALUE = /^[#\w.%() ,-]{1,40}$/;
  function handElement(node) {
    var el = node && node.nodeType === 1 ? node : node && node.parentElement;
    return el && el !== document.body && el !== document.documentElement && !domOurs(el) ? el : null;
  }
  function handLabel(el) {
    var named = el.closest('[data-block]');
    if (named) return String(named.getAttribute('data-block')).slice(0, 60);
    var words = deckWords(el);
    return words ? words.slice(0, 40) : String(el.localName);
  }
  function handHtml(el) {
    // The browser writes a struck word as <strike>; a board keeps <s>.
    return deckClean(String(el.innerHTML).replace(/<(\/?)strike(?=[\s>\/])/gi, '<$1s'));
  }
  function handNear(el, rect) {
    var box = el.getBoundingClientRect();
    return Math.abs(box.left - rect.x) <= 1.5 && Math.abs(box.top - rect.y) <= 1.5 && Math.abs(box.width - rect.width) <= 1.5 && Math.abs(box.height - rect.height) <= 1.5;
  }
  // The block the host picked: under the middle of its box with that very box, else the one its selector names.
  function handFind(rect, selector) {
    var at = document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2);
    for (var node = handElement(at); node; node = handElement(node.parentElement)) if (handNear(node, rect)) return node;
    // Scrolled since the pick (a note opened again): the block its selector alone names.
    try {
      var named = selector ? document.querySelectorAll(selector) : [];
      if (named.length === 1) return handElement(named[0]);
      return named.length > 1 && handNear(named[0], rect) ? handElement(named[0]) : null;
    } catch (e) { return null; }
  }
  // The selected words of the held text; null where nothing of it is selected.
  function handRange() {
    var selection = getSelection();
    if (!hand || !hand.editable || !selection || !selection.rangeCount || selection.isCollapsed) return null;
    var range = selection.getRangeAt(0);
    return hand.el.contains(range.startContainer) && hand.el.contains(range.endContainer) ? range : null;
  }
  function handTell() {
    var message = { type: 'tk:hand-state', on: false };
    if (hand) {
      var range = handRange();
      var at = (range && handElement(range.startContainer.nodeType === 1 ? range.startContainer.firstChild || range.startContainer : range.startContainer)) || hand.el;
      message = {
        type: 'tk:hand-state', on: true, tpl: hand.tpl, fp: hand.fp, editable: hand.editable, dynamic: hand.dynamic,
        changed: hand.editable && handHtml(hand.el) !== hand.was, selected: !!range, size: deckRound(parseFloat(getComputedStyle(at).fontSize) || 0)
      };
    }
    var said = JSON.stringify(message);
    if (said === handTold) return;
    handTold = said;
    tellHostDom(message);
  }
  function handCaret(el, at) {
    el.focus({ preventScroll: true });
    var range = document.caretRangeFromPoint ? document.caretRangeFromPoint(at.x, at.y) : null;
    if (!range && document.caretPositionFromPoint) {
      var position = document.caretPositionFromPoint(at.x, at.y);
      if (position) { range = document.createRange(); range.setStart(position.offsetNode, position.offset); }
    }
    if (!range || !el.contains(range.startContainer)) return;
    range.collapse(true);
    var selection = getSelection();
    selection.removeAllRanges();
    selection.addRange(range);
  }
  function handStart(el, caret) {
    handEnd(false);
    var text = deckTextAt(el) === el;
    var source = deckSourceOf(el);
    hand = {
      el: el, tpl: deckNumber(el), fp: deckFingerprint(el), editable: text, textKey: text ? deckTextKey(el) : undefined,
      dynamic: !text && !!source && deckOwnWords(el) && String(source.textContent).indexOf('{{') >= 0,
      was: deckClean(el.innerHTML), shot: handSnapshot(el)
    };
    syncBoardMotion();
    if (text) {
      if (!handCss) {
        // The host draws the frame of the held block: here only the caret and the selection are the text's.
        handCss = document.createElement('style');
        handCss.setAttribute('data-tk-library-mark', '');
        handCss.textContent = '[data-tk-hand]{outline:none !important;cursor:text !important;-webkit-user-select:text !important;user-select:text !important;-webkit-user-modify:read-write}';
        document.documentElement.appendChild(handCss);
      }
      el.setAttribute('data-tk-hand', '');
      el.setAttribute('contenteditable', 'true');
      el.setAttribute('spellcheck', 'false');
      if (caret) handCaret(el, caret);
    }
    handTell();
  }
  // What a held element holds, node by node: the board's engine goes on holding these very nodes.
  function handSnapshot(node) {
    return {
      node: node, value: node.nodeType === 3 ? node.nodeValue : null, style: node.nodeType === 1 ? node.getAttribute('style') : null,
      kids: Array.prototype.map.call(node.childNodes, handSnapshot)
    };
  }
  function handRestore(shot) {
    shot.kids.forEach(function (kid) {
      if (kid.value !== null) { kid.node.nodeValue = kid.value; return; }
      if (kid.node.nodeType !== 1) return;
      if (kid.style === null) kid.node.removeAttribute('style'); else kid.node.setAttribute('style', kid.style);
      handRestore(kid);
    });
    shot.node.replaceChildren.apply(shot.node, shot.kids.map(function (kid) { return kid.node; }));
  }
  function handRevert(edit) {
    if (edit.editable && handHtml(edit.el) !== edit.was) handRestore(edit.shot);
  }
  // The block wears what the source is getting, until the board is loaded again.
  function handWear(el, style) {
    Object.keys(style).forEach(function (prop) {
      var value = style[prop];
      if (HAND_STYLES[prop] === 1 && typeof value === 'string' && HAND_VALUE.test(value)) el.style.setProperty(prop, value);
    });
  }
  function handEnd(save, style) {
    if (!hand) return;
    var edit = hand;
    hand = null;
    var el = edit.el;
    var html = edit.editable ? handHtml(el) : edit.was;
    if (!save) handRevert(edit);
    if (edit.editable) {
      el.removeAttribute('data-tk-hand');
      el.removeAttribute('contenteditable');
      el.removeAttribute('spellcheck');
      if (document.activeElement === el) el.blur();
      var selection = getSelection();
      if (selection) selection.removeAllRanges();
    }
    if (save && edit.tpl !== null) {
      // A plain caption can keep its original text node even if contenteditable replaced it.
      // The normal template refresh can then preserve the running scene. A change of markup
      // still needs the full reload, since the engine owns the previous tree.
      if (html !== edit.was) {
        var original = edit.shot.kids.length === 1 && edit.shot.kids[0];
        if (original && original.value !== null && !el.children.length) {
          original.node.nodeValue = el.textContent;
          if (el.firstChild !== original.node || el.childNodes.length !== 1) el.replaceChildren(original.node);
        } else handStale = true;
      }
      tellHostDom({ type: 'tk:hand-save', tpl: edit.tpl, textKey: edit.textKey, fp: edit.fp, was: edit.was, html: html === edit.was ? null : html });
      // After the host has taken its preview off the block.
      if (style) setTimeout(function () { handWear(el, style); }, 150);
    }
    handTell();
    syncBoardMotion();
  }
  // A colour or a size of the selected words: a span around them, the same property taken off what it holds.
  function handWrap(prop, value) {
    var range = handRange();
    if (!range || (prop !== 'color' && prop !== 'font-size')) return;
    if (value !== null && (typeof value !== 'string' || !HAND_VALUE.test(value))) return;
    var piece = range.extractContents();
    Array.prototype.forEach.call(piece.querySelectorAll('span'), function (span) {
      span.style.removeProperty(prop);
      if (span.getAttribute('style')) return;
      while (span.firstChild) span.parentNode.insertBefore(span.firstChild, span);
      span.parentNode.removeChild(span);
    });
    var wrap = document.createElement('span');
    if (value !== null) wrap.style.setProperty(prop, value);
    wrap.appendChild(piece);
    range.insertNode(wrap);
    range.selectNodeContents(wrap);
    var selection = getSelection();
    selection.removeAllRanges();
    selection.addRange(range);
  }
  // The block a pick means: a bare piece of a text (a bold word, a colored one) is its whole line, the element the hand
  // edits (as the slot's bridge does, wholeBlock).
  function handPiece(el) {
    var tag = String(el.tagName).toLowerCase();
    if (!/^(?:b|strong|i|em|u|s|br|span)$/.test(tag)) return false;
    var names = Array.prototype.map.call(el.attributes, function (a) { return a.name; }).filter(function (name) { return name !== 'data-dc-tpl'; });
    return tag === 'span' ? names.join() === 'style' && deckPieceStyle(el) : names.length === 0;
  }
  function wholeBlock(el) {
    // A piece the hand has just made has no number yet; above it there is a numbered block of the board.
    while (el && el.parentElement && handPiece(el) && el.parentElement.closest('[data-dc-tpl]')) el = el.parentElement;
    return el;
  }
  if (parentWin) {
    window.addEventListener('pagehide', function () { handEnd(false); deckLeave(true); });
    window.addEventListener('contextmenu', function (event) {
      if (!handMenu || picking || deckOn) return;
      var target = pickTarget(event);
      // The menu of a text being edited is the browser's (spelling, paste).
      if (hand && hand.editable && hand.el.contains(target)) return;
      event.preventDefault();
      event.stopPropagation();
      if (hand) tellHostDom({ type: 'tk:hand-away' });
      var el = handElement(target);
      var picture = imgOn ? imgAt(event.clientX, event.clientY, true) : null;
      tellHostDom({ type: 'tk:menu', x: Math.round(event.clientX), y: Math.round(event.clientY), label: el ? handLabel(el) : '', image: picture ? imgWord('gen', picture) : null, own: !!picture && picture.kind === 'own' });
    }, true);
    window.addEventListener('dblclick', function (event) {
      if (!handArmed || picking || deckOn) return;
      var target = pickTarget(event);
      if (hand && hand.el.contains(target)) return;
      if (deckTextAt(target)) {
        event.preventDefault();
        tellHostDom({ type: 'tk:hand-pick', x: Math.round(event.clientX), y: Math.round(event.clientY) });
        return;
      }
      var el = target && target.closest ? target.closest('[data-dc-tpl]') : null;
      var source = el && deckOwnWords(el) ? deckSourceOf(el) : null;
      if (source && String(source.textContent).indexOf('{{') >= 0) tellHostDom({ type: 'tk:text-dynamic' });
    }, true);
    window.addEventListener('pointerdown', function (event) {
      handPressedIn = !!hand && hand.el.contains(pickTarget(event));
    }, true);
    // While a block is held, a press on it writes in it and a press away lets go of it: no link or button acts.
    window.addEventListener('click', function (event) {
      if (!hand || picking) return;
      var target = pickTarget(event);
      if (domOurs(target)) return;
      event.preventDefault();
      event.stopPropagation();
      // A selection dragged out of the text ends outside it and is not a press away.
      if (!handPressedIn && !hand.el.contains(target)) tellHostDom({ type: 'tk:hand-away' });
    }, true);
    window.addEventListener('paste', function (event) {
      if (!hand || !hand.editable || !hand.el.contains(event.target)) return;
      event.preventDefault();
      var words = event.clipboardData ? event.clipboardData.getData('text/plain') : '';
      document.execCommand('insertText', false, words.replace(/\s+/g, ' '));
    }, true);
    window.addEventListener('keydown', function (event) {
      if (!hand) return;
      var enter = event.key === 'Enter' && !event.shiftKey && !event.isComposing && hand.el.contains(event.target);
      if (event.key !== 'Escape' && !enter) return;
      event.preventDefault();
      event.stopPropagation();
      tellHostDom({ type: 'tk:hand-key', key: event.key });
    }, true);
    window.addEventListener('input', function (event) {
      if (hand && hand.el.contains(event.target)) handTell();
    }, true);
    document.addEventListener('selectionchange', function () {
      if (hand) handTell();
    });
    window.addEventListener('message', function (event) {
      var data = event.data;
      if (event.source !== parentWin || event.origin !== hostOrigin || !data || typeof data !== 'object') return;
      var point = typeof data.x === 'number' && typeof data.y === 'number' && isFinite(data.x) && isFinite(data.y);
      if (data.type === 'tk:menu-mode' && typeof data.on === 'boolean') handMenu = data.on;
      if (data.type === 'tk:text-mode' && typeof data.on === 'boolean') {
        handArmed = data.on;
        if (!data.on) handEnd(false);
      }
      // The slot's bridge picks where it is there; a board shown without it picks here.
      if (data.type === 'tk:pick-at' && point && !slotBridge) {
        var at = wholeBlock(document.elementFromPoint(data.x, data.y));
        if (at && pickable(at)) tellPicked(at, data.x, data.y);
      }
      if (data.type === 'tk:hand' && handArmed && !deckOn) {
        var rect = data.rect;
        var sized = rect && [rect.x, rect.y, rect.width, rect.height].every(function (v) { return typeof v === 'number' && isFinite(v); });
        var el = sized ? handFind(rect, typeof data.selector === 'string' ? data.selector : '') : null;
        var caret = data.caret && isFinite(data.caret.x) && isFinite(data.caret.y) ? data.caret : null;
        // The host asked anew: it hears the state whatever was said before.
        handTold = '';
        if (el) handStart(el, caret); else { handEnd(false); handTell(); }
      }
      if (!hand) return;
      if (data.type === 'tk:hand-cmd' && HAND_CMDS[data.cmd] === 1 && handRange()) {
        hand.el.focus({ preventScroll: true });
        try { document.execCommand('styleWithCSS', false, false); } catch (e) {}
        document.execCommand(data.cmd, false, null);
        handTell();
      }
      if (data.type === 'tk:hand-wrap') { handWrap(data.prop, data.value); handTell(); }
      if (data.type === 'tk:hand-revert') { handRevert(hand); handTell(); }
      if (data.type === 'tk:hand-end') handEnd(data.save === true, data.style && typeof data.style === 'object' ? data.style : null);
    });
  }
  // Drawing a picture into an element (Sinopia's picture generation). A pick tells what the host needs to write
  // one into the board's source: the element's template number and fingerprint (null when the source does not name it),
  // its shape, whether it is an <img>, and what it was drawn from (data-gen-prompt, data-gen-job).
  function genInfo(el) {
    var n = deckNumber(el);
    var source = n === null ? null : deckSourceOf(el);
    if (!source) return { tpl: null, was: '', ratio: 0, image: false, gen: null };
    var box = el.getBoundingClientRect();
    var prompt = el.getAttribute('data-gen-prompt');
    var job = el.getAttribute('data-gen-job');
    return {
      tpl: n, was: deckFingerprint(el), ratio: box.height > 0 ? Math.round(box.width / box.height * 100) / 100 : 0,
      image: el.localName === 'img' || deckBackdrop(el),
      gen: prompt && job ? { prompt: prompt.slice(0, 1000), job: job.slice(0, 40) } : null
    };
  }
  function genTell(message, el) {
    var g = genInfo(el);
    message.tpl = g.tpl;
    message.was = g.was;
    message.ratio = g.ratio;
    message.gen = g.gen;
  }
  function deckBackdrop(el) {
    var image = getComputedStyle(el).backgroundImage;
    return !!image && image !== 'none';
  }
  // The picture, or the empty block, under a click that is not a text.
  function deckVisualAt(node) {
    var slide = deckSlide();
    var el = node && node.nodeType === 1 ? node : node && node.parentElement;
    el = el && el.closest ? el.closest('[data-dc-tpl]') : null;
    var found = null;
    for (var up = el; up && up !== slide && up !== document.body && !domOurs(up); up = up.parentElement) {
      if (deckNumber(up) === null) break;
      if (up.localName === 'img' || deckBackdrop(up)) { found = up; break; }
    }
    found = found || deckBlockAt(node);
    if (!found && slide && deckNumber(slide) !== null) found = slide;
    return found && genInfo(found).tpl !== null ? found : null;
  }
  function deckVisualTell(force) {
    var el = deckVisual.el;
    var g = genInfo(el);
    var message = {
      type: 'tk:deck-select', tpl: g.tpl, label: deckName(el), kind: g.image ? 'image' : 'block', size: 0, rect: deckRect(el),
      was: g.was, ratio: g.ratio, gen: g.gen
    };
    var signature = JSON.stringify(message);
    if (!force && deckVisual.sig === signature) return;
    deckVisual.sig = signature;
    tellDeck(message);
  }
  function deckVisualSelect(el) {
    if (deckVisual && deckVisual.el === el) { deckVisualTell(true); return; }
    deckVisualEnd(false);
    el.setAttribute('data-tk-deck-pick', '');
    deckVisual = { el: el, tpl: deckNumber(el), sig: '' };
    deckVisualTell(true);
  }
  function deckVisualEnd(tell) {
    if (!deckVisual) return;
    deckVisual.el.removeAttribute('data-tk-deck-pick');
    deckVisual = null;
    if (tell) tellDeck({ type: 'tk:deck-deselect' });
  }
  // The engine draws again on a change of the board (a picture written into it): the selection follows its element and
  // tells the host the new fingerprint and what the element was drawn from.
  function deckVisualSync() {
    if (!deckVisual) return;
    var el = deckSame(deckVisual.tpl)[0];
    if (!el) { deckVisualEnd(true); return; }
    if (el !== deckVisual.el) {
      deckVisual.el.removeAttribute('data-tk-deck-pick');
      deckVisual.el = el;
    }
    if (!el.hasAttribute('data-tk-deck-pick')) el.setAttribute('data-tk-deck-pick', '');
    deckVisualTell(false);
  }
  // While a picture is being drawn the element shows a soft, blurred, moving veil (`tk:gen {tpl, on}` from the host).
  var genVeils = {};
  var genCss = null;
  var genFrame = 0;
  function genStyle() {
    if (genCss) return;
    genCss = document.createElement('style');
    genCss.setAttribute('data-tk-library-mark', '');
    genCss.textContent = '[data-tk-gen-veil]{position:fixed;z-index:2147483000;pointer-events:none;overflow:hidden;opacity:0;transition:opacity 320ms cubic-bezier(.22,1,.36,1);'
      + 'backdrop-filter:blur(14px) saturate(1.2);-webkit-backdrop-filter:blur(14px) saturate(1.2);background:rgba(255,255,255,.28)}'
      + '[data-tk-gen-veil][data-on]{opacity:1}'
      + '[data-tk-gen-veil]::after{content:"";position:absolute;inset:-40%;background:linear-gradient(115deg,transparent 35%,rgba(255,255,255,.55) 50%,transparent 65%);'
      + 'animation:tk-gen-sweep 1.8s cubic-bezier(.45,0,.2,1) infinite}'
      + '@keyframes tk-gen-sweep{from{transform:translateX(-60%)}to{transform:translateX(60%)}}'
      + '@media (prefers-reduced-motion:reduce){[data-tk-gen-veil]::after{animation:none}}';
    document.documentElement.appendChild(genCss);
  }
  function genPlace() {
    genFrame = 0;
    var keys = Object.keys(genVeils);
    keys.forEach(function (key) {
      var veil = genVeils[key];
      var el = deckSame(Number(key))[0];
      if (!el) { veil.setAttribute('hidden', ''); return; }
      veil.removeAttribute('hidden');
      var r = el.getBoundingClientRect();
      var radius = getComputedStyle(el).borderRadius;
      veil.style.cssText = 'left:' + r.left + 'px;top:' + r.top + 'px;width:' + r.width + 'px;height:' + r.height + 'px;border-radius:' + radius;
    });
    if (keys.length) genFrame = requestAnimationFrame(genPlace);
  }
  function genVeil(tpl, on) {
    var veil = genVeils[tpl];
    if (on && !veil) {
      genStyle();
      veil = document.createElement('div');
      veil.setAttribute('data-tk-gen-veil', '');
      document.documentElement.appendChild(veil);
      genVeils[tpl] = veil;
      if (!genFrame) genFrame = requestAnimationFrame(genPlace);
      genPlace();
      requestAnimationFrame(function () { veil.setAttribute('data-on', ''); });
    }
    if (!on && veil) {
      delete genVeils[tpl];
      veil.removeAttribute('data-on');
      setTimeout(function () { veil.remove(); }, 340);
    }
  }
  window.addEventListener('message', function (event) {
    var data = event.data;
    if (!parentWin || event.source !== parentWin || event.origin !== hostOrigin || !data || typeof data !== 'object') return;
    if (data.type === 'tk:gen' && typeof data.tpl === 'number' && data.tpl >= 0 && data.tpl % 1 === 0 && typeof data.on === 'boolean') genVeil(data.tpl, data.on);
  });
  // A quick edit said out loud, on the board (`tk:live {tpl, phase}` from the host): the block it is about is found —
  // a dashed ring; it is being changed — a solid ring with a sweep of light; it is done — one flash, then nothing.
  // `phase: null` takes the ring away.
  var liveMark = null;
  var liveCss = null;
  var liveFrame = 0;
  var liveTimer = 0;
  function liveStyle() {
    if (liveCss) return;
    liveCss = document.createElement('style');
    liveCss.setAttribute('data-tk-library-mark', '');
    liveCss.textContent = '[data-tk-live]{position:fixed;z-index:2147483001;pointer-events:none;overflow:hidden;box-sizing:border-box;opacity:0;'
      + 'transition:opacity 260ms cubic-bezier(.22,1,.36,1),border-color 260ms,box-shadow 420ms cubic-bezier(.22,1,.36,1);border:2px dashed rgba(10,132,255,.9);border-radius:6px}'
      + '[data-tk-live][data-on]{opacity:1}'
      + '[data-tk-live][data-phase=editing]{border-style:solid}'
      + '[data-tk-live][data-phase=editing]::after{content:"";position:absolute;inset:-40%;background:linear-gradient(115deg,transparent 40%,rgba(10,132,255,.22) 50%,transparent 60%);'
      + 'animation:tk-live-sweep 1.4s cubic-bezier(.45,0,.2,1) infinite}'
      + '[data-tk-live][data-phase=done]{border-style:solid;animation:tk-live-flash 900ms cubic-bezier(.22,1,.36,1) forwards}'
      + '@keyframes tk-live-sweep{from{transform:translateX(-60%)}to{transform:translateX(60%)}}'
      + '@keyframes tk-live-flash{0%{background:rgba(10,132,255,.28);box-shadow:0 0 0 0 rgba(10,132,255,.5)}100%{background:transparent;box-shadow:0 0 0 14px rgba(10,132,255,0)}}'
      + '@media (prefers-reduced-motion:reduce){[data-tk-live]::after,[data-tk-live][data-phase=done]{animation:none}}';
    document.documentElement.appendChild(liveCss);
  }
  function livePlace() {
    liveFrame = 0;
    if (!liveMark) return;
    var el = deckSame(liveMark.tpl)[0];
    if (!el) { liveMark.node.setAttribute('hidden', ''); }
    else {
      liveMark.node.removeAttribute('hidden');
      var r = el.getBoundingClientRect();
      liveMark.node.style.cssText = 'left:' + (r.left - 4) + 'px;top:' + (r.top - 4) + 'px;width:' + (r.width + 8) + 'px;height:' + (r.height + 8) + 'px';
    }
    liveFrame = requestAnimationFrame(livePlace);
  }
  function liveOff() {
    clearTimeout(liveTimer);
    if (!liveMark) return;
    var node = liveMark.node;
    liveMark = null;
    cancelAnimationFrame(liveFrame);
    liveFrame = 0;
    node.removeAttribute('data-on');
    setTimeout(function () { node.remove(); }, 280);
  }
  function liveSet(tpl, phase) {
    if (phase === null) { liveOff(); return; }
    if (liveMark && liveMark.tpl !== tpl) liveOff();
    clearTimeout(liveTimer);
    if (!liveMark) {
      liveStyle();
      var node = document.createElement('div');
      node.setAttribute('data-tk-live', '');
      document.documentElement.appendChild(node);
      liveMark = { tpl: tpl, node: node };
      livePlace();
      requestAnimationFrame(function () { node.setAttribute('data-on', ''); });
    }
    liveMark.node.setAttribute('data-phase', phase);
    if (phase === 'done') liveTimer = setTimeout(liveOff, 1100);
  }
  window.addEventListener('message', function (event) {
    var data = event.data;
    if (!parentWin || event.source !== parentWin || event.origin !== hostOrigin || !data || typeof data !== 'object') return;
    if (data.type === 'tk:live' && typeof data.tpl === 'number' && data.tpl >= 0 && data.tpl % 1 === 0 &&
      (data.phase === null || data.phase === 'found' || data.phase === 'editing' || data.phase === 'done')) liveSet(data.tpl, data.phase);
  });
  // Without a picked block the host gives the changed lines of the board (`tk:live-find {hint}`): the block they make is
  // found by a style it now wears or a text it now says, and flashes.
  function liveNorm(s) { return String(s).replace(/\s+/g, ' ').replace(/\s*([:;])\s*/g, '$1').trim().toLowerCase(); }
  function liveFind(hint) {
    var found = null;
    var decls = String(hint).match(/[a-z-]+\s*:\s*[^;"'{}<>]+/gi) || [];
    if (decls.length) {
      var styled = document.querySelectorAll('[data-dc-tpl][style]');
      for (var i = 0; i < styled.length && !found; i += 1) {
        var own = liveNorm(styled[i].getAttribute('style') || '');
        for (var k = 0; k < decls.length; k += 1) {
          var d = liveNorm(decls[k]);
          if (d.length >= 6 && own.indexOf(d) >= 0) { found = styled[i]; break; }
        }
      }
    }
    if (!found) {
      var words = String(hint).replace(/<[^>]*>/g, '\n').replace(/\{\{[^}]*\}\}/g, '\n').split('\n')
        .map(function (w) { return w.replace(/\s+/g, ' ').trim(); })
        .filter(function (w) { return w.length >= 3 && !/[{};=]/.test(w); })
        .sort(function (a, b) { return b.length - a.length; });
      if (words.length) {
        var all = document.querySelectorAll('[data-dc-tpl]');
        for (var j = all.length - 1; j >= 0 && !found; j -= 1) {
          var text = (all[j].textContent || '').replace(/\s+/g, ' ');
          if (text.indexOf(words[0]) >= 0) found = all[j];
        }
      }
    }
    if (!found) return;
    var tpl = Number(found.getAttribute('data-dc-tpl'));
    if (isFinite(tpl) && tpl >= 0) { liveSet(tpl, 'editing'); requestAnimationFrame(function () { liveSet(tpl, 'done'); }); }
  }
  window.addEventListener('message', function (event) {
    var data = event.data;
    if (!parentWin || event.source !== parentWin || event.origin !== hostOrigin || !data || typeof data !== 'object') return;
    if (data.type === 'tk:live-find' && typeof data.hint === 'string' && data.hint.length <= 2000) setTimeout(function () { liveFind(data.hint); }, 0);
  });
  // Pictures on the page, where the host says the person may change them (`tk:images {on}`; a guest's or a shared link's
  // page is never told). A picture under the pointer (an <img>, or a block with a background image the board's source
  // names) shows a small button inside it, «Edit»; a touch on one shows it too (there is no hover). An empty place for a
  // picture (a block with data-image-slot, or an <img> with no real src) shows «Generate» the same way. A press
  // tells the host (`tk:image-act`) which block, what it holds and where it is; the host opens the editor or the generator.
  // A picture whose source is filled in by {{ }} says nothing: a write into it would be refused. A remote picture
  // (another site's) offers only «Generate», which replaces it. The button keeps inside the block and off its text.
  var IMG_TEXT = { edit: T('Edit'), gen: T('Generate'), hide: T('Do not show these buttons again') };
  var IMG_PATHS = {
    hide: 'M6 6l12 12M18 6L6 18',
    edit: 'M4 20h4l10.5-10.5a2.1 2.1 0 0 0-3-3L5 17v3zM13.5 8.5l3 3',
    gen: 'M12 3l1.8 5.2L19 10l-5.2 1.8L12 17l-1.8-5.2L5 10l5.2-1.8zM18.5 15l.8 2.2 2.2.8-2.2.8-.8 2.2-.8-2.2-2.2-.8 2.2-.8z'
  };
  var IMG_MIN = 40;
  var IMG_ROOM = 8;
  var IMG_WIDE = 150;
  var IMG_TALL = 64;
  var IMG_PICTURE_EXT = /\.(png|jpe?g|webp)$/i;
  var imgOn = false;
  // The scale the host shows this page at (a deck's slide is the page shrunk to the stage): the buttons are drawn at 1 / it, so
  // they are the same size on the screen at any scale.
  var imgScale = 1;
  var imgCss = null;
  var imgHover = null;
  // The host's word on the buttons (`tips`): true, they have a cross that puts them away for good; false, the person has
  // pressed it and the right click's menu does their work; null, a host without that menu (a deck): no cross.
  var imgTips = null;
  var imgFrame = 0;
  var imgPointer = null;
  var imgTap = null;
  var imgObserver = null;
  var imgPinned = false;
  function imgStyle() {
    if (imgCss) return;
    imgCss = document.createElement('style');
    imgCss.setAttribute('data-tk-library-mark', '');
    imgCss.textContent = '[data-tk-img-grp]{position:fixed;z-index:2147482900;display:flex;gap:calc(4px*var(--k,1));opacity:0;transform:scale(.94);pointer-events:none;'
      + 'transition:opacity 150ms cubic-bezier(.22,1,.36,1),transform 150ms cubic-bezier(.22,1,.36,1)}'
      + '[data-tk-img-grp][data-on]{opacity:1;transform:none}[data-tk-img-grp][data-on] [data-tk-img-btn]{pointer-events:auto}'
      + '[data-tk-img-btn]{box-sizing:border-box;display:inline-flex;align-items:center;justify-content:center;gap:calc(6px*var(--k,1));height:calc(28px*var(--k,1));padding:0 calc(11px*var(--k,1)) 0 calc(9px*var(--k,1));'
      + 'margin:0;border:0;border-radius:calc(14px*var(--k,1));background:rgba(18,18,20,.76);color:#fff;font:500 calc(12px*var(--k,1))/1 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;letter-spacing:0;cursor:pointer;'
      + 'white-space:nowrap;-webkit-backdrop-filter:blur(calc(8px*var(--k,1)));backdrop-filter:blur(calc(8px*var(--k,1)));box-shadow:0 calc(1px*var(--k,1)) calc(5px*var(--k,1)) rgba(0,0,0,.28);pointer-events:none;'
      + 'transition:background-color 120ms;-webkit-tap-highlight-color:transparent;touch-action:manipulation}'
      + '[data-tk-img-btn]:hover{background:rgba(18,18,20,.92)}'
      + '[data-tk-img-btn]:focus-visible{outline:calc(2px*var(--k,1)) solid #fff;outline-offset:calc(1px*var(--k,1))}'
      + '[data-tk-img-btn] svg{width:calc(15px*var(--k,1));height:calc(15px*var(--k,1));flex:none;fill:none;stroke:currentColor;stroke-width:1.8;stroke-linecap:round;stroke-linejoin:round}'
      + '[data-tk-img-btn][data-more],[data-tk-img-grp][data-icon] [data-tk-img-btn]{width:calc(28px*var(--k,1));padding:0}[data-tk-img-btn][data-more] span,[data-tk-img-grp][data-icon] [data-tk-img-btn] span{display:none}'
      + '@media (pointer:coarse){[data-tk-img-btn]{height:calc(36px*var(--k,1));border-radius:calc(18px*var(--k,1));font-size:calc(13px*var(--k,1))}[data-tk-img-btn][data-more],[data-tk-img-grp][data-icon] [data-tk-img-btn]{width:calc(36px*var(--k,1))}}'
      + '@media (prefers-reduced-motion:reduce){[data-tk-img-grp],[data-tk-img-btn]{transition:none}}';
    document.documentElement.appendChild(imgCss);
  }
  function imgPill(act, more) {
    var btn = document.createElement('button');
    btn.type = 'button';
    btn.setAttribute('data-tk-img-btn', act);
    btn.setAttribute('data-tk-library-mark', '');
    if (more) btn.setAttribute('data-more', '');
    btn.setAttribute('aria-label', IMG_TEXT[act]);
    btn.title = IMG_TEXT[act];
    var svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    svg.setAttribute('viewBox', '0 0 24 24');
    svg.setAttribute('aria-hidden', 'true');
    var path = document.createElementNS('http://www.w3.org/2000/svg', 'path');
    path.setAttribute('d', IMG_PATHS[act]);
    svg.appendChild(path);
    var label = document.createElement('span');
    label.textContent = IMG_TEXT[act];
    btn.appendChild(svg);
    btn.appendChild(label);
    return btn;
  }
  // A group of buttons over a picture: «Edit» for a picture of the project, «Generate» for an empty place or a remote
  // picture; a picture drawn from a brief also keeps a small «Generate» beside «Edit» (it can be drawn again).
  // `press(act)` is told which one was pressed.
  function imgButton(acts, press) {
    imgStyle();
    var grp = document.createElement('div');
    grp.setAttribute('data-tk-img-grp', '');
    grp.setAttribute('data-tk-library-mark', '');
    acts.forEach(function (act, at) {
      var pill = imgPill(act, at > 0);
      pill.addEventListener('click', function (event) {
        event.preventDefault();
        event.stopPropagation();
        press(act);
      });
      grp.appendChild(pill);
    });
    document.documentElement.appendChild(grp);
    return grp;
  }
  function imgDrop(btn) {
    if (!btn) return;
    btn.removeAttribute('data-on');
    setTimeout(function () { btn.remove(); }, 180);
  }
  // What the board's source says the picture of an element is; null when a write into it would be refused or there is
  // nothing to offer. kind: 'slot' (empty place), 'own' (a picture of the project: «Edit»), 'remote' (only «Generate»).
  function imgSrcPath(value) {
    var v = String(value || '').trim();
    if (!v) return { empty: true, path: '' };
    // A heavy file of the project is served by its content (/__h/<hash>/<name>): it is the project's own, its path is in the board's file.
    if (/^\/__h\/[0-9a-f]{32}\//.test(v)) return { empty: false, path: '', hashed: true };
    if (/^[a-z][a-z0-9+.-]*:/i.test(v) || v.charAt(0) === '/' || v.indexOf('//') === 0) return { empty: false, path: '' };
    v = v.replace(/^\.\//, '').replace(/[?#].*$/, '');
    try { v = decodeURIComponent(v); } catch (e) { return { empty: false, path: '' }; }
    if (!IMG_PICTURE_EXT.test(v) || v.split('/').some(function (part) { return part === '' || part === '.' || part === '..'; })) return { empty: false, path: '' };
    return { empty: false, path: v };
  }
  function imgInfo(el) {
    if (!el || el.nodeType !== 1 || domOurs(el)) return null;
    var g = genInfo(el);
    if (g.tpl === null) return null;
    // Only a board at the root of the project can be written (a wrapper's page, a file in a folder, cannot).
    if (!/^[^\/\\]+\.dc\.html$/.test(projectPath(location.href) || '')) return null;
    var source = deckSourceOf(el);
    if (!source) return null;
    var slotMark = el.hasAttribute('data-image-slot');
    var prompt = String(el.getAttribute('data-image-prompt') || '').trim().slice(0, 1000);
    var kind;
    var src = '';
    if (el.localName === 'img') {
      var raw = source.getAttribute('src');
      if (raw !== null && String(raw).indexOf('{{') >= 0) return null;
      // A drawn icon is no picture to be generated.
      if (/^data:image\/svg|\.svg(?:[?#]|$)/i.test(String(raw))) return null;
      if (source.hasAttribute('srcset') && String(source.getAttribute('srcset')).indexOf('{{') >= 0) return null;
      var parsed = imgSrcPath(raw);
      if (parsed.empty || /placeholder/i.test(String(raw))) kind = 'slot';
      else if (parsed.path || parsed.hashed) { kind = 'own'; src = parsed.path; }
      else kind = 'remote';
    } else {
      var style = String(source.getAttribute('style') || '');
      if (style.indexOf('{{') >= 0) return null;
      var url = /background(?:-image)?\s*:[^;]*url\(\s*(["']?)([^"')]+)\1\s*\)/i.exec(style);
      var computed = getComputedStyle(el).backgroundImage;
      var painted = !!computed && computed.indexOf('url(') >= 0;
      if (url && painted && !/^data:|\.svg(?:[?#]|$)/i.test(url[2])) {
        var own = imgSrcPath(url[2]);
        if (own.path || own.hashed) { kind = 'own'; src = own.path; } else kind = 'remote';
      // A background of the page's styles (an icon, an arrow, a texture) is not the block's picture; a place that holds a
      // picture or controls is filled.
      } else if (slotMark && !painted && !el.querySelector('img[src]:not([src=""]), picture, video, canvas, a, button, input')) kind = 'slot';
      else return null;
    }
    if (slotMark && kind !== 'slot') slotMark = false;
    var trail = String(el.getAttribute('data-gen-from') || '').split(/\s+/).map(function (part) { return imgSrcPath(part).path; }).filter(Boolean);
    return { el: el, kind: kind, src: src, slot: kind === 'slot', brief: prompt, tpl: g.tpl, was: g.was, ratio: g.ratio, gen: g.gen, from: trail.slice(-12).join(' ') };
  }
  function imgIsPicture(el) {
    if (!el || el.nodeType !== 1) return false;
    if (el.localName === 'img') return true;
    if (el.hasAttribute('data-image-slot')) return true;
    var image = getComputedStyle(el).backgroundImage;
    return !!image && image.indexOf('url(') >= 0;
  }
  function imgVisible(el) {
    var r = el.getBoundingClientRect();
    var left = Math.max(0, r.left);
    var top = Math.max(0, r.top);
    var right = Math.min(innerWidth, r.right);
    var bottom = Math.min(innerHeight, r.bottom);
    return (right - left) * imgScale >= IMG_MIN && (bottom - top) * imgScale >= IMG_MIN ? { left: left, top: top, width: right - left, height: bottom - top } : null;
  }
  // The button's room is free when what is on top of its corners and middle is the picture itself or something with no
  // words and nothing to press.
  function imgFree(el, left, top, w, h, btn) {
    var e = 2 / imgScale;
    var points = [[left + e, top + e], [left + w - e, top + e], [left + e, top + h - e], [left + w - e, top + h - e], [left + w / 2, top + h / 2]];
    for (var i = 0; i < points.length; i += 1) {
      var stack = document.elementsFromPoint(points[i][0], points[i][1]);
      var top1 = null;
      for (var j = 0; j < stack.length; j += 1) if (stack[j] !== btn && !domOurs(stack[j])) { top1 = stack[j]; break; }
      if (!top1 || top1 === el) continue;
      if (/^(A|BUTTON|INPUT|TEXTAREA|SELECT|LABEL)$/.test(top1.tagName)) return false;
      for (var c = top1.firstChild; c; c = c.nextSibling) if (c.nodeType === 3 && String(c.nodeValue).trim()) return false;
    }
    return true;
  }
  function imgPlaceButton(btn, el, slot) {
    var vis = imgVisible(el);
    if (!vis) { btn.removeAttribute('data-on'); return false; }
    var small = vis.width * imgScale < IMG_WIDE || vis.height * imgScale < IMG_TALL;
    btn.style.setProperty('--k', String(1 / imgScale));
    var room = IMG_ROOM / imgScale;
    if (small) btn.setAttribute('data-icon', ''); else btn.removeAttribute('data-icon');
    var w = btn.offsetWidth || 90 / imgScale;
    var h = btn.offsetHeight || 28 / imgScale;
    var left;
    var top;
    if (slot) {
      left = vis.left + (vis.width - w) / 2;
      top = vis.top + (vis.height - h) / 2;
    } else {
      var corners = [[vis.left + vis.width - w - room, vis.top + room], [vis.left + room, vis.top + room],
        [vis.left + vis.width - w - room, vis.top + vis.height - h - room], [vis.left + room, vis.top + vis.height - h - room]];
      var chosen = corners[0];
      for (var i = 0; i < corners.length; i += 1) {
        if (imgFree(el, corners[i][0], corners[i][1], w, h, btn)) { chosen = corners[i]; break; }
      }
      left = chosen[0];
      top = chosen[1];
    }
    btn.style.left = Math.round(left) + 'px';
    btn.style.top = Math.round(top) + 'px';
    return true;
  }
  function imgTell(act, info) { tellDeck(imgWord(act, info)); }
  function imgWord(act, info) {
    var r = info.el.getBoundingClientRect();
    return {
      type: 'tk:image-act', act: act, tpl: info.tpl, was: info.was, ratio: info.ratio, gen: info.gen, from: info.from, src: info.src, slot: info.slot,
      brief: info.brief, label: deckName(info.el), file: projectPath(location.href) || '', rect: [deckRound(r.left), deckRound(r.top), deckRound(r.width), deckRound(r.height)], vw: innerWidth, vh: innerHeight
    };
  }
  function imgActsOf(info) {
    // A remote picture and an empty place can only be drawn; a picture of the project is changed.
    var acts = info.kind !== 'own' ? ['gen'] : info.gen ? ['edit', 'gen'] : ['edit'];
    return imgTips === true ? acts.concat('hide') : acts;
  }
  function imgShowHover(info) {
    if (imgHover && imgHover.info.el === info.el && imgHover.info.tpl === info.tpl) {
      imgHover.info = info;
      imgPlaceButton(imgHover.btn, info.el, info.slot);
      return;
    }
    imgHideHover();
    var btn = imgButton(imgActsOf(info), function (act) {
      if (act === 'hide') { imgTips = false; imgHideHover(); tellDeck({ type: 'tk:images-hide' }); return; }
      var now = imgHover && imgHover.btn === btn ? imgHover.info : info;
      imgTell(act, imgInfo(now.el) || now);
    });
    imgHover = { btn: btn, info: info };
    if (imgPlaceButton(btn, info.el, info.slot)) requestAnimationFrame(function () { btn.setAttribute('data-on', ''); });
  }
  function imgHideHover() {
    if (!imgHover) return;
    imgDrop(imgHover.btn);
    imgHover = null;
    imgPinned = false;
  }
  // The topmost picture at a point of the page, with what is known of it; the button itself counts as "stay".
  // `loose` (the right click's menu): words over the picture do not hide it.
  function imgAt(x, y, loose) {
    var stack = document.elementsFromPoint(x, y);
    var over = [];
    for (var i = 0; i < stack.length; i += 1) {
      var el = stack[i];
      if (el.hasAttribute && (el.hasAttribute('data-tk-img-btn') || el.hasAttribute('data-tk-img-grp'))) { if (loose) continue; return 'keep'; }
      if (domOurs(el)) continue;
      if (el === document.documentElement || el === document.body) continue;
      var info = imgIsPicture(el) ? imgInfo(el) : null;
      if (info) {
        if (genVeils[info.tpl] || !imgVisible(el)) return null;
        for (var j = 0; j < over.length && !loose; j += 1) {
          // What lies over it is the pointer's: a block of its own colour, a control, words (but an empty place's own caption).
          var own = el.contains(over[j]);
          if (imgPressed(over[j]) || !own && imgOpaque(over[j]) || !(own && info.slot) && imgWords(over[j])) return null;
        }
        return info;
      }
      over.push(el);
    }
    return null;
  }
  function imgPressed(el) { return /^(A|BUTTON|INPUT|TEXTAREA|SELECT|LABEL)$/.test(el.tagName); }
  function imgOpaque(el) { var color = getComputedStyle(el).backgroundColor; return /^rgb\(/.test(color) || /^(IMG|VIDEO|CANVAS)$/.test(el.tagName); }
  function imgWords(el) {
    for (var c = el.firstChild; c; c = c.nextSibling) if (c.nodeType === 3 && String(c.nodeValue).trim()) return true;
    return false;
  }
  function imgBusy() {
    return picking || deckDrag || deckEditing || document.documentElement.hasAttribute('data-tk-deck-drag') || (deckOn && deckMode !== 'edit');
  }
  function imgMove() {
    imgFrame = 0;
    if (!imgOn || imgTips === false || !imgPointer || imgBusy()) { if (imgHover && !imgPinned) imgHideHover(); return; }
    if (imgPointer.touch) return;
    var found = imgAt(imgPointer.x, imgPointer.y);
    if (found === 'keep') return;
    if (found) imgShowHover(found); else if (!imgPinned) imgHideHover();
  }
  function imgPlaceAll() {
    imgFrame = 0;
    if (!imgOn) return;
    if (imgHover && genVeils[imgHover.info.tpl]) imgHideHover();
    if (imgHover) {
      if (!document.contains(imgHover.info.el) || !imgPlaceButton(imgHover.btn, imgHover.info.el, imgHover.info.slot)) imgHideHover();
    }
  }
  function imgSchedule() { if (!imgFrame) imgFrame = requestAnimationFrame(imgPlaceAll); }
  function imgSet(on) {
    if (on === imgOn) { if (on) imgSchedule(); return; }
    imgOn = on;
    if (!on) {
      imgHideHover();
      if (imgObserver) { imgObserver.disconnect(); imgObserver = null; }
      return;
    }
    imgObserver = new MutationObserver(function (records) {
      for (var i = 0; i < records.length; i += 1) if (!domOurs(records[i].target)) { imgSchedule(); return; }
    });
    imgObserver.observe(document.documentElement, { childList: true, subtree: true, attributes: true, attributeFilter: ['src', 'style', 'class', 'data-image-slot'] });
    imgSchedule();
  }
  window.addEventListener('pointermove', function (event) {
    if (!imgOn || event.pointerType === 'touch') return;
    imgPointer = { x: event.clientX, y: event.clientY, touch: false };
    if (!imgFrame) imgFrame = requestAnimationFrame(imgMove);
  }, true);
  window.addEventListener('mouseout', function (event) {
    if (!event.relatedTarget && imgHover && !imgPinned) imgHideHover();
  });
  window.addEventListener('scroll', function () { if (imgOn) { if (imgHover && !imgPinned) imgHideHover(); imgSchedule(); } }, true);
  window.addEventListener('resize', function () { if (imgOn) imgSchedule(); });
  window.addEventListener('load', function () { if (imgOn) imgSchedule(); });
  // A touch has no hover: a tap on a picture shows the button on it (and stays), a tap elsewhere takes it away.
  window.addEventListener('pointerdown', function (event) {
    if (!imgOn || event.pointerType !== 'touch') return;
    imgTap = { x: event.clientX, y: event.clientY, at: realDate(), id: event.pointerId };
  }, true);
  window.addEventListener('pointerup', function (event) {
    var tap = imgTap;
    imgTap = null;
    if (!imgOn || event.pointerType !== 'touch' || !tap || tap.id !== event.pointerId) return;
    if (Math.abs(event.clientX - tap.x) + Math.abs(event.clientY - tap.y) > 10 || realDate() - tap.at > 500 || imgTips === false || imgBusy()) return;
    var found = imgAt(event.clientX, event.clientY);
    if (found === 'keep') return;
    imgPointer = { x: event.clientX, y: event.clientY, touch: true };
    if (found) { imgShowHover(found); imgPinned = true; }
    else { imgPinned = false; imgHideHover(); }
  }, true);
  window.addEventListener('message', function (event) {
    var data = event.data;
    if (!parentWin || event.source !== parentWin || event.origin !== hostOrigin || !data || typeof data !== 'object') return;
    if (data.type === 'tk:images' && typeof data.on === 'boolean') {
      var k = Number(data.scale);
      var next = isFinite(k) && k >= 0.05 && k <= 8 ? k : 1;
      var moved = next !== imgScale;
      imgScale = next;
      var tips = typeof data.tips === 'boolean' ? data.tips : null;
      if (tips !== imgTips) { imgTips = tips; imgHideHover(); }
      imgSet(data.on);
      if (moved && imgOn) imgSchedule();
    }
    // The veil over a place being drawn takes its «Generate» away; when it is gone the place is looked at again.
    if (data.type === 'tk:gen') setTimeout(imgSchedule, 0);
  });
  if (parentWin) { try { parentWin.postMessage({ type: 'tk:images-hello' }, hostOrigin); } catch (e) {} }
  function showTweaks(open) {
    // The host's settings are opened by the person's own button there: an agent's command and a key do not open them.
    if (hosted) return;
    tweaksOpen = open;
    store(PANEL_OPEN, open ? '1' : '');
    renderTweaks();
    paint();
    reportState();
  }
  var stateTimer = 0;
  function reportState() {
    // The browser of an agent's own check is not what the person has open.
    if (guest || navigator.webdriver && !parentWin) return;
    clearTimeout(stateTimer);
    stateTimer = setTimeout(function () {
      var board = currentBoard();
      var state = {
        board: board ? { title: board.title, path: projectPath(location.href) } : null,
        // Whether the person sees the board now, and in what window.
        open: !document.hidden && !quiet && innerWidth > 0, w: innerWidth, h: innerHeight,
        controls: readControls().map(function (item) { return { name: item.name, value: item.value, options: (item.options || []).map(function (option) { return option.value; }), editor: item.editor }; })
      };
      if (!hosted) state.panel = tweaksOpen ? (tweaksFolded ? 'folded' : 'open') : 'closed';
      // In the body: a board with many settings makes an address the proxies on the way refuse.
      var to = '/__lib/state?a=' + encodeURIComponent(id) + controlAddress();
      function brief() {
        var all = readControls();
        state.controls = all.filter(function (item) { return item.value !== item.def; }).map(function (item) { return { name: item.name, value: item.value }; });
        state.rest = 'default';
        try { fetch(to + '&s=' + encodeURIComponent(JSON.stringify(state)), { cache: 'no-store' }).catch(function () {}); } catch (e) {}
      }
      try { fetch(to, { method: 'POST', cache: 'no-store', headers: { 'Content-Type': 'text/plain' }, body: JSON.stringify(state) }).then(function (res) { if (!res.ok) brief(); }, brief); } catch (e) {}
    }, 250);
  }
  document.addEventListener('visibilitychange', reportState);
  window.addEventListener('resize', reportState);
  function findBoard(name) {
    for (var i = 0; i < boards.length; i += 1) {
      var item = boards[i];
      if (item.title === name || projectPath(new URL(item.href, location.href).href) === name) return item;
    }
    return null;
  }
  /** A command of an agent: { board, view, panel: show|hide|fold|unfold, props: { name: value } }. */
  function control(command) {
    if (!command || typeof command !== 'object') return;
    var board = currentBoard();
    if (command.board) {
      var target = findBoard(String(command.board));
      // The pane handles board navigation. A legacy broadcast must never
      // navigate its sandbox past the slot or edit a different board.
      if ((hosted || here().searchParams.has('__tkChat')) && (!target || target !== board)) return;
      if (target && target !== board) { go(target.href); board = target; }
    }
    if (hosted && parentWin && (command.view === 'phone' || command.view === 'desktop')) {
      try { parentWin.postMessage({ type: 'tk:view', view: command.view }, hostOrigin); } catch (e) {}
    } else if (command.view === 'phone' || command.view === 'desktop') {
      var other = siblingOf(board, command.view === 'phone');
      if (other && other !== board) go(other.href);
    }
    if (command.panel === 'show' || command.panel === 'unfold') { tweaksFolded = false; store(PANEL_FOLDED, ''); showTweaks(true); }
    if (command.panel === 'fold') { tweaksFolded = true; store(PANEL_FOLDED, '1'); showTweaks(true); }
    if (command.panel === 'hide') showTweaks(false);
    if (command.props && typeof command.props === 'object') {
      setTimeout(function () {
        readControls().forEach(function (item) {
          if (Object.prototype.hasOwnProperty.call(command.props, item.name)) putControl(item, command.props[item.name]);
        });
      }, 150);
    }
  }
  onControl = function (command) { control(command); setTimeout(reportState, 400); };
  onQuiet = reportState;

  /** Boards grouped like the admin's menu: a section, its screens, and a desktop and a phone version of each. */
  function boardGroups(needle) {
    var groups = [];
    var bySection = {};
    boards.forEach(function (item) {
      if (needle && item.title.toLowerCase().indexOf(needle) < 0) return;
      var phone = item.title.indexOf(MOBILE_SUFFIX) >= 0;
      var base = item.title.split(MOBILE_SUFFIX).join('');
      var cut = base.indexOf(' - ');
      var section = cut < 0 ? base : base.slice(0, cut);
      var screen = cut < 0 ? T('Main') : base.slice(cut + 3);
      if (!bySection[section]) { bySection[section] = { name: section, screens: [], byScreen: {} }; groups.push(bySection[section]); }
      var group = bySection[section];
      if (!group.byScreen[screen]) { group.byScreen[screen] = { name: screen, desktop: null, phone: null }; group.screens.push(group.byScreen[screen]); }
      group.byScreen[screen][phone ? 'phone' : 'desktop'] = item;
    });
    return groups;
  }
  function mount(list) {
    boards = list;
    var byWrapper = {};
    boards.forEach(function (item) { if (item.wrapper) byWrapper[new URL(item.wrapper, location.origin).pathname] = item.href; });
    document.addEventListener('click', function (event) {
      if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
      var link = event.target && event.target.closest ? event.target.closest('a[href]') : null;
      if (!link) return;
      var href = boardHref(link, event);
      if (!href) return;
      var url;
      try { url = new URL(href, location.href); } catch (e) { return; }
      if (url.origin !== location.origin) return;
      var page = byWrapper[url.pathname];
      if (!page) return;
      event.preventDefault();
      location.href = carryTheme(page);
    });

    var bar = make('div', { class: 'bar', role: 'toolbar', 'aria-label': T('Boards of the Sinopia Studio project') });
    var pill = make('div', { class: 'pill' });
    var expand = iconButton('boards', T('Show the boards bar'));
    pill.appendChild(expand);
    var panels = [];
    var closeAll = function () { panels.forEach(function (item) { item.close(); }); };
    var popover = function (trigger, title, searchable, items) {
      var panel = make('div', { class: 'panel', role: 'dialog', 'aria-label': title, hidden: '' });
      var search = searchable ? make('input', { type: 'search', placeholder: T('Find a board'), 'aria-label': T('Find a board'), autocomplete: 'off' }) : null;
      var rows = make('div', { class: 'list' });
      if (search) panel.appendChild(search);
      panel.appendChild(rows);
      var render = function () {
        var needle = search ? search.value.trim().toLowerCase() : '';
        rows.textContent = '';
        var found = 0;
        items.forEach(function (item) {
          if (needle && item.text.toLowerCase().indexOf(needle) < 0) return;
          found += 1;
          var row = make('button', { type: 'button', 'aria-current': String(item.current), title: item.text }, item.text);
          row.addEventListener('click', function () { closeAll(); item.pick(); });
          rows.appendChild(row);
        });
        if (!found) rows.appendChild(make('div', { class: 'empty' }, T('No such board')));
      };
      var entry = {
        close: function () { panel.hidden = true; trigger.setAttribute('aria-expanded', 'false'); },
        open: function () {
          closeAll();
          panel.hidden = false;
          trigger.setAttribute('aria-expanded', 'true');
          if (search) search.value = '';
          render();
          var mark = rows.querySelector('[aria-current="true"]');
          if (mark) mark.scrollIntoView({ block: 'nearest' });
          (search || mark || rows.querySelector('button') || trigger).focus();
        }
      };
      trigger.setAttribute('aria-haspopup', 'dialog');
      trigger.setAttribute('aria-expanded', 'false');
      trigger.addEventListener('click', function () { if (panel.hidden) entry.open(); else entry.close(); });
      panel.addEventListener('keydown', function (event) {
        if (event.key === 'Escape') { entry.close(); trigger.focus(); }
        if (event.key === 'Enter' && search && event.composedPath()[0] === search) { var first = rows.querySelector('button'); if (first) first.click(); }
      });
      if (search) search.addEventListener('input', render);
      panels.push(entry);
      root.appendChild(panel);
      return entry;
    };

    var boardFinder = function (trigger, board) {
      var panel = make('div', { class: 'panel finder', role: 'dialog', 'aria-label': T('Boards of the project'), hidden: '' });
      var searchable = boards.length > 6;
      var search = null;
      var rows = make('div', { class: 'list' });
      if (searchable) {
        var box = make('div', { class: 'search' });
        box.innerHTML = ICONS.search;
        search = make('input', { type: 'search', placeholder: T('Find a board'), 'aria-label': T('Find a board'), autocomplete: 'off', spellcheck: 'false' });
        box.appendChild(search);
        panel.appendChild(box);
      }
      panel.appendChild(rows);
      var shown = false;
      var timer = 0;
      var items = function () { return Array.prototype.slice.call(rows.querySelectorAll('.item')); };
      var render = function () {
        rows.textContent = '';
        var groups = boardGroups(search ? search.value.trim().toLowerCase() : '');
        groups.forEach(function (group) {
          rows.appendChild(make('div', { class: 'group' }, group.name));
          group.screens.forEach(function (screen) {
            var both = !!(screen.desktop && screen.phone);
            [['desktop', T('Desktop')], ['phone', T('Phone')]].forEach(function (pair) {
              var item = screen[pair[0]];
              if (!item) return;
              var row = make('button', { type: 'button', class: 'item', title: item.title, 'aria-current': String(item === board) });
              var thumb = make('span', { class: 'thumb' });
              thumb.innerHTML = ICONS[pair[0]];
              row.appendChild(thumb);
              row.appendChild(make('span', { class: 'name' }, screen.name));
              if (both || pair[0] === 'phone') row.appendChild(make('span', { class: 'dev' }, '· ' + pair[1]));
              if (item === board) {
                var tick = make('span', { class: 'tick' });
                tick.innerHTML = ICONS.check;
                row.appendChild(tick);
              }
              row.addEventListener('click', function () { closeAll(); go(item.href); });
              rows.appendChild(row);
            });
          });
        });
        if (!groups.length) rows.appendChild(make('div', { class: 'empty' }, T('No such board')));
      };
      var entry = {
        close: function () {
          if (!shown) return;
          shown = false;
          panel.removeAttribute('data-open');
          trigger.setAttribute('aria-expanded', 'false');
          clearTimeout(timer);
          timer = setTimeout(function () { panel.hidden = true; }, 150);
        },
        open: function () {
          closeAll();
          clearTimeout(timer);
          shown = true;
          panel.hidden = false;
          trigger.setAttribute('aria-expanded', 'true');
          if (search) search.value = '';
          render();
          void panel.offsetWidth;
          panel.setAttribute('data-open', '');
          var mark = rows.querySelector('.item[aria-current="true"]');
          if (mark) mark.scrollIntoView({ block: 'center' });
          (search || mark || items()[0] || trigger).focus({ preventScroll: true });
        }
      };
      trigger.setAttribute('aria-haspopup', 'dialog');
      trigger.setAttribute('aria-expanded', 'false');
      trigger.addEventListener('click', function () { if (shown) entry.close(); else entry.open(); });
      var focusAt = function (list, at) {
        var target = list[Math.max(0, Math.min(list.length - 1, at))];
        if (!target) return;
        if (target === list[0]) rows.scrollTop = 0;
        target.focus();
      };
      panel.addEventListener('keydown', function (event) {
        if (event.key === 'Escape') { event.stopPropagation(); entry.close(); trigger.focus(); return; }
        var from = event.composedPath()[0];
        var inSearch = !!search && from === search;
        var list = items();
        var at = list.indexOf(from);
        if (event.key === 'Enter' && inSearch) { event.preventDefault(); if (list[0]) list[0].click(); return; }
        if (event.key === 'ArrowDown') { event.preventDefault(); focusAt(list, inSearch ? 0 : at + 1); return; }
        if (event.key === 'ArrowUp') {
          event.preventDefault();
          if (inSearch) focusAt(list, list.length - 1);
          else if (at <= 0 && search) { rows.scrollTop = 0; search.focus(); }
          else focusAt(list, at - 1);
          return;
        }
        if (inSearch) return;
        if (event.key === 'Home') { event.preventDefault(); focusAt(list, 0); return; }
        if (event.key === 'End') { event.preventDefault(); focusAt(list, list.length - 1); return; }
        if (search && event.key.length === 1 && !event.metaKey && !event.ctrlKey && !event.altKey) search.focus();
      });
      if (search) search.addEventListener('input', render);
      panels.push(entry);
      root.appendChild(panel);
      return entry;
    };

    paint = function () {
      panels.forEach(function (item) { item.close(); });
      Array.prototype.slice.call(root.querySelectorAll('.panel')).forEach(function (node) { node.remove(); });
      panels = [];
      bar.textContent = '';
      var index = -1;
      for (var i = 0; i < boards.length; i += 1) if (isBoard(boards[i].href)) { index = i; break; }
      var board = index >= 0 ? boards[index] : null;

      var prev = iconButton('prev', T('Previous board · ['));
      prev.addEventListener('click', function () { step(-1); });
      var pick = make('button', { type: 'button', title: T('All boards') });
      pick.appendChild(make('span', { class: 'board' }, board ? board.title : T('Boards')));
      if (index >= 0) pick.appendChild(make('span', { class: 'count' }, index + 1 + '/' + boards.length));
      var caret = make('span', {});
      caret.innerHTML = ICONS.down;
      pick.appendChild(caret);
      var next = iconButton('next', T('Next board · ]'));
      next.addEventListener('click', function () { step(1); });
      bar.appendChild(prev);
      bar.appendChild(pick);
      bar.appendChild(next);
      boardFinder(pick, board);

      bar.appendChild(make('span', { class: 'sep' }));
      var gear = iconButton('sliders', tweaksOpen ? T('Hide states') : T('Board states: screen, theme, properties'));
      gear.setAttribute('aria-pressed', String(tweaksOpen));
      gear.addEventListener('click', function () { showTweaks(!tweaksOpen); });
      bar.appendChild(gear);
      bar.appendChild(make('span', { class: 'sep' }));
      var collapse = iconButton('hide', T('Collapse the boards bar'));
      collapse.addEventListener('click', function () { setCollapsed(true); expand.focus(); });
      bar.appendChild(collapse);
      renderTweaks();
      reportState();
    };

    document.addEventListener('pointerdown', function (event) { if (event.composedPath().indexOf(host) < 0) closeAll(); }, true);
    var setCollapsed = function (on) {
      bar.hidden = on;
      pill.hidden = !on;
      if (on) closeAll();
      store(COLLAPSED, on ? '1' : '');
    };
    expand.addEventListener('click', function () { setCollapsed(false); });
    document.addEventListener('keydown', function (event) {
      if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.altKey) return;
      var target = event.composedPath()[0];
      if (target && (target.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(target.tagName || ''))) return;
      if (event.key === '[') { event.preventDefault(); step(-1); }
      if (event.key === ']') { event.preventDefault(); step(1); }
      if (!hosted && (event.key === 's' || event.key === '\u044b')) { event.preventDefault(); showTweaks(!tweaksOpen); }
    });

    root.appendChild(bar);
    root.appendChild(pill);
    paint();
    setCollapsed(stored(COLLAPSED) === '1');
    showError();
  }

  var LINK_MISSING = T('No such page in the project: ');
  // Links between pages. A plain link to another board of the project — `<a href="./Checkout.dc.html">`, with
  // the target's props in its query (`?variant=Mobile&loading=true`) and a block in its hash (`#pay`) — or one that
  // names the page by its title or file (`sinopia:page/Checkout?variant=Mobile#pay`). Framed by the platform, the frame
  // does not go there itself: the host is told (`tk:go`) and switches its page, its settings and its view; a click
  // with ⌘/Ctrl/Shift (or target=_blank) asks for a tab of its own. While a block is being picked the click is the
  // pick's, and while a slide is edited it is the edit's (Alt + click follows the link there). Opened alone in a browser
  // tab, a link to a file is the browser's own and its props are taken at the target's load (below).
  var PAGE_SCHEME = 'sinopia:page/';
  var PAGE_FILE = /\.dc\.html$/i;
  var LINK_PROPS_MAX = 40;
  var LINK_TEXT_MAX = 2000;
  function decodedPath(path) { try { return decodeURIComponent(path); } catch (e) { return path; } }
  function linkProps(params) {
    var out = {};
    var count = 0;
    params.forEach(function (value, key) {
      if (key === 'tkv' || count >= LINK_PROPS_MAX || key.length > 80) return;
      out[key] = value.slice(0, LINK_TEXT_MAX);
      count += 1;
    });
    return out;
  }
  // Resolve only actual destinations. Otherwise "#" becomes the current .dc.html file.
  function boardHref(link, event) {
    var raw = String(link.getAttribute('href') || '').trim();
    if (!raw || raw === '#') event.preventDefault();
    return raw.charAt(0) === '#' ? '' : raw;
  }
  function pageLinkOf(raw) {
    if (raw.slice(0, PAGE_SCHEME.length).toLowerCase() === PAGE_SCHEME) {
      var rest = raw.slice(PAGE_SCHEME.length);
      var cut = rest.search(/[?#]/);
      var tail = new URL('http://page/' + (cut < 0 ? '' : rest.slice(cut)));
      return { ref: decodedPath(cut < 0 ? rest : rest.slice(0, cut)).slice(0, 300), file: false, props: linkProps(tail.searchParams), hash: decodedPath(tail.hash.slice(1)).slice(0, 200) };
    }
    var url;
    try { url = new URL(raw, location.href); } catch (e) { return null; }
    if (url.origin !== location.origin || !PAGE_FILE.test(url.pathname)) return null;
    return { ref: decodedPath(url.pathname).slice(0, 600), from: decodedPath(location.pathname).slice(0, 600), file: true, props: linkProps(url.searchParams), hash: decodedPath(url.hash.slice(1)).slice(0, 200) };
  }
  // A link's words are text: a switch takes «true»/«1», a number its digits, a choice the option whose words they are.
  function linkValue(item, text) {
    if (item.editor === 'boolean') return text === 'true' || text === '1' || text === '' ? true : text === 'false' || text === '0' ? false : undefined;
    if (item.options && item.options.length) {
      for (var i = 0; i < item.options.length; i += 1) if (String(item.options[i].value) === text) return item.options[i].value;
      return undefined;
    }
    if (isNumeric(item)) { var n = Number(text); return text !== '' && isFinite(n) ? n : undefined; }
    return text;
  }
  function boardNamed(ref) {
    var wanted = ref.replace(PAGE_FILE, '');
    for (var i = 0; i < boards.length; i += 1) {
      var item = boards[i];
      var file = decodedPath(new URL(item.href, location.origin).pathname).split('/').pop() || '';
      if (item.title === ref || file === ref || file.replace(PAGE_FILE, '') === wanted) return item;
    }
    return null;
  }
  function linkSay(text) {
    toast.textContent = text;
    toast.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(function () { toast.hidden = true; }, 2400);
  }
  window.addEventListener('click', function (event) {
    if (event.defaultPrevented || picking || event.button !== 0) return;
    var link = event.target && event.target.closest ? event.target.closest('a[href]') : null;
    var href = link && boardHref(link, event);
    var target = href && pageLinkOf(href);
    if (!target) return;
    event.preventDefault();
    if (deckOn && deckMode === 'edit' && !event.altKey) return;
    var tab = event.metaKey || event.ctrlKey || event.shiftKey || link.getAttribute('target') === '_blank';
    if (parentWin) {
      try {
        parentWin.postMessage({ type: 'tk:go', ref: target.ref, file: target.file, from: target.from || '', props: target.props, hash: target.hash, tab: tab }, hostOrigin);
      } catch (e) {}
      return;
    }
    var dest;
    if (target.file) dest = new URL(link.getAttribute('href'), location.href);
    else {
      var board = boardNamed(target.ref);
      if (!board) { linkSay(LINK_MISSING + target.ref); return; }
      dest = new URL(board.href, location.origin);
      Object.keys(target.props).forEach(function (key) { dest.searchParams.set(key, target.props[key]); });
      dest.hash = target.hash;
    }
    if (tab) window.open(dest.href, '_blank', 'noopener'); else location.href = dest.href;
  });
  // The block a link names (its id or its data-block) is scrolled to once the page has drawn it.
  function scrollToBlock(name) {
    if (!name) return;
    var tries = 0;
    (function look() {
      var el = document.getElementById(name);
      if (!el) { try { el = document.querySelector('[data-block="' + (window.CSS && CSS.escape ? CSS.escape(name) : name) + '"]'); } catch (e) { el = null; } }
      if (el) { el.scrollIntoView({ block: 'start', behavior: 'smooth' }); return; }
      if (tries++ < 50) setTimeout(look, 100);
    })();
  }
  // The props a link carried (the target's own query) are laid over the board's defaults once its runtime is up.
  function takeLinkProps(values) {
    var tries = 0;
    (function look() {
      var ready = isDesignBoard() && window.__dcRegistry && window.__dcRegistry[window.__dcRootName()];
      if (!ready) { if (tries++ < 100) setTimeout(look, 100); return; }
      var name = window.__dcRootName();
      var entry = window.__dcRegistry[name];
      var next = {};
      var current = entry.propOverrides || {};
      var changed = false;
      for (var key in current) next[key] = current[key];
      readControls().forEach(function (item) {
        if (!item.live || !Object.prototype.hasOwnProperty.call(values, item.name)) return;
        var value = typeof values[item.name] === 'string' ? linkValue(item, values[item.name]) : values[item.name];
        if (value !== undefined) value = fitValue(item, value);
        if (value === undefined) return;
        next[item.name] = value;
        changed = true;
      });
      if (!changed) return;
      window.__dcSetProps(name, next);
      setTimeout(function () { renderTweaks(); reportState(); tellHost(false); }, 0);
    })();
  }
  (function () {
    var values = linkProps(here().searchParams);
    if (Object.keys(values).length) takeLinkProps(values);
    scrollToBlock(decodedPath(location.hash.slice(1)));
  })();
  // The host that followed a link hands the link's props and block to the board it opened (`tk:go-take`).
  window.addEventListener('message', function (event) {
    var data = event.data;
    if (!parentWin || event.source !== parentWin || event.origin !== hostOrigin || !data || data.type !== 'tk:go-take') return;
    if (data.props && typeof data.props === 'object') {
      var values = {};
      Object.keys(data.props).slice(0, LINK_PROPS_MAX).forEach(function (key) {
        var value = data.props[key];
        if (typeof value === 'string') values[key] = value.slice(0, LINK_TEXT_MAX);
      });
      takeLinkProps(values);
    }
    if (typeof data.hash === 'string') scrollToBlock(data.hash.slice(0, 200));
    tellFrame();
  });
  // The frame the board asks for (its data-props' `$preview`), told to the host that opened it for a link: a narrow one
  // is a phone's page, and the host shows it in a phone (`tk:frame`; 0 × 0 for a board that fills the window).
  function tellFrame() {
    var tries = 0;
    (function look() {
      var entry = isDesignBoard() && window.__dcRegistry && window.__dcRegistry[window.__dcRootName()];
      if (!entry) { if (tries++ < 100) setTimeout(look, 100); return; }
      var preview = entry.preview && typeof entry.preview === 'object' ? entry.preview : null;
      if (!preview) {
        var logic = document.querySelector('script[data-dc-script]');
        try { preview = (JSON.parse(logic && logic.getAttribute('data-props') || '{}') || {}).$preview; } catch (e) { preview = null; }
      }
      preview = preview && typeof preview === 'object' ? preview : {};
      var w = Number(preview.width) || 0;
      var h = Number(preview.height) || 0;
      try { parentWin.postMessage({ type: 'tk:frame', w: w > 0 ? Math.round(w) : 0, h: h > 0 ? Math.round(h) : 0 }, hostOrigin); } catch (e) {}
    })();
  }

  var attach = function () { document.documentElement.appendChild(host); showError(); };
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', attach); else attach();
})();
