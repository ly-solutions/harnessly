// Static file servers do not push edits. Only the pane's local path slots opt in,
// and only for documents with file validators. Leave dev-server HMR in charge.
export const watchStaticPage = (prefix: string, version: string) => {
  const page = location.href;
  const root = location.origin + prefix + '/';
  if (!page.startsWith(root)) return;
  const request = window.fetch.bind(window);
  let edited = false;
  document.addEventListener('input', (event) => {
    if (event.isTrusted) edited = true;
  });
  document.addEventListener(
    'DOMContentLoaded',
    () => {
      if (
        document.querySelector(
          'script[src*="/@vite/client"],script[src*="/_next/"],script[src*="livereload"]',
        )
      )
        return;
      const route = location.pathname + location.search;
      const styles = [
        ...new Set(
          Array.from(
            document.querySelectorAll<HTMLLinkElement>('link[rel~="stylesheet"][href]'),
            (link) => link.href,
          ).filter((url) => url.startsWith(root)),
        ),
      ];
      const versions = new Map([[page, version]]);
      // Keep the old sheet until the replacement has loaded. Only the changed
      // stylesheet gets a new URL, so other assets and the scroll position stay.
      const refreshStyle = (url: string) => {
        for (const link of document.querySelectorAll<HTMLLinkElement>('link[rel~="stylesheet"][href]')) {
          const href = new URL(link.href);
          href.searchParams.delete('__hl_style');
          if (href.href !== url || link.disabled) continue;
          const next = link.cloneNode(false) as HTMLLinkElement;
          href.searchParams.set('__hl_style', versions.get(url)!);
          next.href = href.href;
          next.onload = () => link.remove();
          next.onerror = () => next.remove();
          link.after(next);
        }
      };
      let index = 0;
      let misses = 0;
      let pending = false;
      let first = true;
      let visible = true;
      if (typeof IntersectionObserver !== 'undefined') {
        new IntersectionObserver(([entry]) => {
          visible = entry.isIntersecting;
        }).observe(document.documentElement);
      }
      const active = () =>
        visible && !edited && !document.hidden && location.pathname + location.search === route;
      const check = async (url: string) => {
        try {
          const response = await request(url, {
            method: 'HEAD',
            cache: 'no-store',
            credentials: 'include',
            redirect: 'error',
            headers: { 'X-Hl-Watch': '1' },
            signal: AbortSignal.timeout(5000),
          });
          const next = response.ok && response.headers.get('X-Hl-Version');
          if (!next) return null;
          const before = versions.get(url);
          versions.set(url, next);
          return !!before && before !== next;
        } catch {
          return null;
        }
      };
      const tick = async () => {
        if (edited) return;
        if (active()) {
          // At most two HEADs in flight, even for sites with many stylesheets.
          const style = styles[index++ % styles.length];
          const [html, css] = await Promise.all([check(page), style ? check(style) : false]);
          // A dynamic handler can give every HEAD a different validator. Do not
          // loop on a document whose first HEAD already disagrees with its GET.
          if (first && html) return;
          if (html !== null) first = false;
          pending ||= !!html;
          if (css && active()) refreshStyle(style);
          if (html !== null && pending && active()) {
            // The path shim has removed the prefix from location. Reload the keyed
            // document, keeping its current fragment and its asset cache.
            location.replace(page.split('#')[0] + location.hash);
            return;
          }
          misses = html === null ? misses + 1 : 0;
        }
        window.setTimeout(tick, Math.min(15000, 2000 * 2 ** misses));
      };
      void tick();
    },
    { once: true },
  );
};
