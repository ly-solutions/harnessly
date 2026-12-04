// Shared by the installed-shell diagnostics and the hub journey.
(() => {
  const quantile = (values, q) => values.toSorted((a, b) => a - b)[Math.floor((values.length - 1) * q)];
  const frame = () => new Promise(requestAnimationFrame);
  const summarize = (times, elapsed) => ({
    fps: (times.length * 1000) / elapsed,
    p95Ms: quantile(times, 0.95),
    over25Ms: times.filter((n) => n > 25).length,
    frames: times.length,
  });
  const measure = async (ms, work) => {
    const times = [];
    const start = await frame();
    let prior = start;
    for (let now = start; now - start < ms; ) {
      work(now - start);
      now = await frame();
      times.push(now - prior);
      prior = now;
    }
    return summarize(times, prior - start);
  };
  const measurePanels = async (panel, transitions = 7) => {
    if (typeof panel !== 'function') {
      panel.style.transition = 'transform 300ms cubic-bezier(.2,.8,.2,1), opacity 300ms ease-out';
    }
    let open = false;
    const times = [];
    const start = await frame();
    let prior = start;
    for (let transition = 0; transition < transitions; transition += 1) {
      open = !open;
      if (typeof panel === 'function') {
        performance.mark('harnessly-pane-toggle');
        panel();
      } else {
        panel.style.transform = open ? 'translateX(0)' : 'translateX(120%)';
        panel.style.opacity = open ? '1' : '.25';
      }
      const stop = prior + 400;
      while (prior < stop) {
        const next = await frame();
        times.push(next - prior);
        prior = next;
      }
    }
    return summarize(times, prior - start);
  };
  const gpu = async () => {
    const gl = document.createElement('canvas').getContext('webgl2');
    const ext = gl?.getExtension('WEBGL_debug_renderer_info');
    const adapter = await Promise.race([
      navigator.gpu?.requestAdapter().catch(() => null) ?? null,
      new Promise((resolve) => setTimeout(() => resolve(null), 3000)),
    ]);
    return {
      webglVendor: ext ? gl.getParameter(ext.UNMASKED_VENDOR_WEBGL) : null,
      webglRenderer: ext ? gl.getParameter(ext.UNMASKED_RENDERER_WEBGL) : null,
      webgpu: adapter ? { vendor: adapter.info.vendor, architecture: adapter.info.architecture,
        fallback: adapter.info.isFallbackAdapter } : null,
      devicePixelRatio,
      userAgent: navigator.userAgent,
    };
  };
  window.harnesslyPerformanceFixture = {
    gpu,
    measurePanels,
    toggleHubPanel: () => {
      const button = document.querySelector('button.hx-header__tools') ??
        document.querySelector('.hx-pane button.hx-pane__x');
      if (!button) throw new Error('The performance fixture has no panel toggle');
      button.click();
    },
    run: async (scroller, panel) => {
      const longFrames = [];
      const observer = PerformanceObserver.supportedEntryTypes.includes('long-animation-frame')
        ? new PerformanceObserver((list) => {
            longFrames.push(...list.getEntries().map((entry) => ({
              duration: entry.duration,
              blocked: entry.blockingDuration,
              renderAndLayoutMs: entry.styleAndLayoutStart ? entry.startTime + entry.duration - entry.styleAndLayoutStart : 0,
              scripts: (entry.scripts ?? []).map((script) => ({
                name: script.sourceFunctionName || script.invoker,
                ms: script.duration, forcedLayoutMs: script.forcedStyleAndLayoutDuration
              })),
            })));
          })
        : null;
      observer?.observe({ type: 'long-animation-frame' });
      const idle = await measure(1000, () => {});
      let direction = 1;
      scroller.scrollTop = 0;
      if (scroller.scrollHeight <= scroller.clientHeight) throw new Error('The performance fixture has no scrollable chat');
      const scrolling = await measure(2500, () => {
        if (scroller.scrollTop <= 0) direction = 1;
        if (scroller.scrollTop + scroller.clientHeight >= scroller.scrollHeight - 1) direction = -1;
        scroller.scrollTop += direction * 12;
      });
      const panels = await measurePanels(panel);
      observer?.disconnect();
      return { idle, scrolling, panels, longFrames, visibility: document.visibilityState };
    },
    observeFileDrop: () => {
      const field = document.querySelector(".hx-stage .hx-composer__input");
      const bounds = field.getBoundingClientRect();
      let dropped = null;
      let firstPreview = null;
      let attached = null;
      let over = 0;
      const frameTimes = [];
      const record = (now) => {
        frameTimes.push(now);
        if (!dropped || now - dropped.at < 1000) requestAnimationFrame(record);
      };
      window.addEventListener("dragover", () => (over += 1));
      window.addEventListener(
        "drop",
        (event) => {
          dropped = {
            at: performance.now(),
            size: event.dataTransfer?.files[0]?.size,
          };
        },
        { capture: true, once: true },
      );
      const attachments = new MutationObserver(() => {
        if (!dropped || firstPreview !== null) return;
        attached = document.querySelector('.hx-attach[title="perf-50mib.bin"]');
        if (attached) firstPreview = performance.now() - dropped.at;
      });
      attachments.observe(field.closest(".hx-composer") ?? document.body, {
        childList: true,
        subtree: true,
      });
      requestAnimationFrame(record);
      window.harnesslyFileDrop = () => {
        if (
          !dropped ||
          firstPreview === null ||
          performance.now() - dropped.at < 1000
        )
          return null;
        attachments.disconnect();
        const intervals = frameTimes
          .slice(1)
          .map((now, i) => now - frameTimes[i]);
        const before = intervals.filter(
          (_, i) => frameTimes[i + 1] < dropped.at,
        );
        const after = intervals.filter((_, i) => frameTimes[i] >= dropped.at);
        const frames = (times) => ({
          fps: (times.length * 1000) / times.reduce((a, b) => a + b, 0),
          p95Ms: quantile(times, 0.95),
          droppedOver25Ms: times.filter((n) => n > 25).length,
        });
        return {
          bytes: dropped.size,
          dragOverEvents: over,
          firstPreviewMs: firstPreview,
          drag: frames(before),
          upload: frames(after),
          attachmentStatus: attached.dataset.status,
        };
      };
      return {
        x: bounds.x + bounds.width / 2,
        y: bounds.y + bounds.height / 2,
      };
    },
    input: (input) => {
      window.harnesslyInputFrameMs = [];
      input.addEventListener('input', (event) => {
        requestAnimationFrame(() => window.harnesslyInputFrameMs.push(performance.now() - event.timeStamp));
      });
      input.focus();
    },
  };
})();
