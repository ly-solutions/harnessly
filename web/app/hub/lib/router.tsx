// A small router over the History API: the hub UI has a dozen routes and no need for a library. Paths are matched in
// order; `:name` takes one segment. Links are real anchors (middle-click and "open in a new tab" work); a plain click
// is handled here.
import { type AnchorHTMLAttributes, type MouseEvent, useEffect, useMemo, useSyncExternalStore } from 'react';
import { withBase, withoutBase } from './base';

export interface Match {
  route: string;
  params: Record<string, string>;
}

/** Matches `path` against route patterns like `/s/:slug/setup/machines`; the first that fits wins. */
export const matchRoute = (patterns: readonly string[], path: string): Match | null => {
  const parts = path.split('/').filter(Boolean);
  for (const route of patterns) {
    const want = route.split('/').filter(Boolean);
    if (want.length !== parts.length) continue;
    const params: Record<string, string> = {};
    const ok = want.every((seg, i) => {
      const got = parts[i] ?? '';
      if (seg.startsWith(':')) {
        try {
          params[seg.slice(1)] = decodeURIComponent(got);
        } catch {
          return false;
        }
        return true;
      }
      return seg === got;
    });
    if (ok) return { route, params };
  }
  return null;
};

const DESKTOP_CONSENT = '/api/auth/desktop/authorize';

const routePart = (to: string) => withoutBase(to.split(/[?#]/, 1)[0] ?? '');

/** A path the UI may send the browser to after sign-in. */
export const safeNext = (next: string | null | undefined): string | null => {
  if (!next || !next.startsWith('/') || next.startsWith('//') || next.includes('\\')) return null;
  if (Array.from(next).some((char) => char.charCodeAt(0) <= 32 || char.charCodeAt(0) === 127)) return null;
  const path = routePart(next);
  if (path.startsWith('/api/') && path !== DESKTOP_CONSENT) return null;
  return next;
};

/** A path served by the hub that needs a document navigation. */
export const isOutside = (to: string): boolean => {
  const path = routePart(to);
  return path === '/m' || path.startsWith('/m/') || path === DESKTOP_CONSENT;
};

export interface Loc {
  path: string;
  search: string;
}

const listeners = new Set<() => void>();
let snapshot: Loc | null = null;

const read = (): Loc => {
  const path = withoutBase(location.pathname);
  const search = location.search;
  if (!snapshot || snapshot.path !== path || snapshot.search !== search) snapshot = { path, search };
  return snapshot;
};

const subscribe = (fn: () => void) => {
  listeners.add(fn);
  window.addEventListener('popstate', fn);
  return () => {
    listeners.delete(fn);
    window.removeEventListener('popstate', fn);
  };
};

/** Goes to a path of the hub UI. */
export const navigate = (to: string, opts: { replace?: boolean } = {}) => {
  if (isOutside(to)) {
    if (opts.replace) location.replace(withBase(to));
    else location.assign(withBase(to));
    return;
  }
  if (opts.replace) history.replaceState(null, '', withBase(to));
  else history.pushState(null, '', withBase(to));
  listeners.forEach((fn) => fn());
  window.scrollTo(0, 0);
};

export const useLocation = (): Loc => useSyncExternalStore(subscribe, read, read);

export const useQuery = (): URLSearchParams => {
  const { search } = useLocation();
  return useMemo(() => new URLSearchParams(search), [search]);
};

interface LinkProps extends Omit<AnchorHTMLAttributes<HTMLAnchorElement>, 'href'> {
  to: string;
  replace?: boolean;
}

export const Link = ({ to, replace, onClick, children, ...rest }: LinkProps) => {
  const onLink = (e: MouseEvent<HTMLAnchorElement>) => {
    onClick?.(e);
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    if (rest.target && rest.target !== '_self') return;
    e.preventDefault();
    if (replace) navigate(to, { replace: true });
    else navigate(to);
  };
  return (
    <a {...rest} href={withBase(to)} onClick={onLink}>
      {children}
    </a>
  );
};

/** Redirects in an effect (never during render). */
export const Redirect = ({ to }: { to: string }) => {
  useEffect(() => {
    navigate(to, { replace: true });
  }, [to]);
  return null;
};
