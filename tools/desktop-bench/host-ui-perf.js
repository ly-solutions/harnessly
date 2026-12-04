// Shared by the installed-shell diagnostics and the hub journey.
(() => {
  const quantile = (values, q) => values.toSorted((a, b) => a - b)[Math.floor((values.length - 1) * q)];
  const frame = () => new Promise(requestAnimationFrame);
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
    return { fps: (times.length * 1000) / (prior - start), p95Ms: quantile(times, 0.95),
      over25Ms: times.filter((n) => n > 25).length, frames: times.length };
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
    run: async (scroller, panel) => {
      const idle = await measure(1000, () => {});
      let direction = 1;
      const scrolling = await measure(2500, () => {
        if (scroller.scrollTop <= 0) direction = 1;
        if (scroller.scrollTop + scroller.clientHeight >= scroller.scrollHeight - 1) direction = -1;
        scroller.scrollTop += direction * 12;
      });
      let toggleAt = -400;
      let open = false;
      panel.style.transition = 'transform 300ms cubic-bezier(.2,.8,.2,1), opacity 300ms ease-out';
      const panels = await measure(2500, (now) => {
        if (now - toggleAt < 400) return;
        open = !open;
        toggleAt = now;
        panel.style.transform = open ? 'translateX(0)' : 'translateX(120%)';
        panel.style.opacity = open ? '1' : '.25';
      });
      return { idle, scrolling, panels, visibility: document.visibilityState };
    },
    input: (input) => {
      window.harnesslyInputFrameMs = [];
      input.addEventListener('input', (event) => {
        requestAnimationFrame((time) => window.harnesslyInputFrameMs.push(time - event.timeStamp));
      });
      input.focus();
    },
  };
})();
