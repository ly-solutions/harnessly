// A document of the hub's reader (`/agents/docs/<slug>`, a link of the feed or the agent's `open`) opens in the pane in
// the «Документы» app's own view, as it opens on the whole screen: the document drawn by the app (headings,
// tables), its comments bound to the chat the pane is of. The reader stays for what only it does: a version, a thread,
// a document of another service (an alias `x-…`); and where the app is not here (not installed, turned off).
// The same document has more addresses than the reader's: the portal's `https://<artifacts>/a/<slug>` (a chip, a card of
// what a turn made, «Документы» of the right column, the agent's `open`) is the same slug, so it opens in the same app tab;
// before HRN-1647 it fell through to the old documents tab of the pane and one document stood in two views.
import type { IInstalledApp } from '@/next/features/app-views/api';
import { APP_OBJECT_RE } from '@/next/routes/app-object';
import { boardPlaceOf, type IBoardPlace } from '@/next/features/pane/board-link';
import { cardKindOf } from '@/next/features/chat/link-card';
import { appConfig, type IAppConfig } from '@/platform/config';

/** The documents app's id, as its package names it (platform/docs-redirect DOCS_APP). */
export const DOCS_APP = 'harnessly.docs';

const DOC_PATH_RE = /^(?:\/[^/]+)*\/docs\/([^/]+)\/?$/;
const READER_ONLY = ['v', 'thread', 'focus', 'legacy'] as const;
/** A document of another service, as the runtime names it (internal/docprovider alias.go). */
const ALIAS_PREFIX = 'x-';

const PORTAL_DOC_RE = /^\/a\/([^/]+)\/?$/;

const originOf = (address: string | null): string | null => {
  if (!address) return null;
  try {
    return new URL(address.replace('{slug}', '')).origin;
  } catch {
    return null;
  }
};

/** The document's slug of a reader's address of this page's origin (or a path) or of the installation's reader (the
 *  hub's, where this page is a machine's own), or of the portal's `/a/<slug>` of the
 *  installation's documents server; null for any other. */
export const docSlugOf = (
  target: string,
  origin: string,
  config: Pick<IAppConfig, 'artifactsUrl'> & Partial<Pick<IAppConfig, 'readerUrl'>> = appConfig(),
): string | null => {
  let url: URL;
  try {
    url = new URL(target, origin);
  } catch {
    return null;
  }
  if (READER_ONLY.some((key) => url.searchParams.has(key))) return null;
  const portal = originOf(config.artifactsUrl);
  const re =
    url.origin === new URL(origin).origin || url.origin === originOf(config.readerUrl ?? null)
      ? DOC_PATH_RE
      : portal !== null && url.origin === portal
        ? PORTAL_DOC_RE
        : null;
  const match = re?.exec(url.pathname);
  if (!match) return null;
  let slug: string;
  try {
    slug = decodeURIComponent(match[1] ?? '');
  } catch {
    return null;
  }
  return APP_OBJECT_RE.test(slug) && !slug.startsWith(ALIAS_PREFIX) ? slug : null;
};

/** Where a document opens in the pane: the documents app's view for the pane and the document's slug; null when the
 *  address is no document of the hub's or the app cannot show it here. */
export const docPlaceOf = (
  target: string,
  apps: readonly IInstalledApp[] | null | undefined,
  origin: string,
  config?: Pick<IAppConfig, 'artifactsUrl'>,
): IBoardPlace | null => {
  const slug = docSlugOf(target, origin, config);
  if (slug === null || !apps) return null;
  const app = apps.find((a) => a.id === DOCS_APP);
  if (!app || app.muted || app.off || app.consent || (app.state !== undefined && app.state !== 'ready'))
    return null;
  const view = app.views.find((v) => v.targets.includes('pane'));
  return view ? { app: app.id, view: view.id, slug } : null;
};

// Declared matches never use credentials, queries or fragments as view data. Only one validated slug crosses into
// the app's pane view. Ambiguous claims do not select an app silently.
function* declaredObjectPlaces(target: string, apps: readonly IInstalledApp[]) {
  if (!target.startsWith('https://')) return;
  try {
    const url = new URL(target);
    if (url.username || url.password) return;
    for (const app of apps) {
      for (const view of app.views) {
        if (!view.targets.includes('pane')) continue;
        for (const link of view.objectLinks ?? []) {
          if (!link.endsWith('/{object}')) continue;
          const prefix = new URL(link.slice(0, -'{object}'.length));
          if (url.origin !== prefix.origin || !url.pathname.startsWith(prefix.pathname)) continue;
          let slug: string;
          try {
            slug = decodeURIComponent(url.pathname.slice(prefix.pathname.length).replace(/\/$/, ''));
          } catch {
            continue;
          }
          if (!APP_OBJECT_RE.test(slug)) continue;
          yield { app, view, slug };
        }
      }
    }
  } catch {
    return;
  }
}

/** Even an unavailable app's object link retains a link to the original. */
export const isDeclaredObjectLink = (target: string, apps: readonly IInstalledApp[]): boolean =>
  !declaredObjectPlaces(target, apps).next().done;

/**
 * The one rule of the pane for a document, board or app object: whatever opened it (the agent's `open`, a chip, a card
 * of the turn, «Документы» of the right column, the old documents list), a board goes to the boards app's tab and a
 * document to the documents app's, one tab each, which comes forward with the object when it is there. Null leaves
 * the address to its old tab (the app is not here, a version or a thread of the reader, another service's document).
 */
export const objectPlaceOf = (
  target: string,
  apps: readonly IInstalledApp[] | null | undefined,
  origin: string,
  config: Pick<IAppConfig, 'artifactsUrl' | 'boardsUrl' | 'readerUrl'> = appConfig(),
): IBoardPlace | null => {
  const builtin = boardPlaceOf(target, apps, config) ?? docPlaceOf(target, apps, origin, config);
  if (builtin) return builtin;
  // Keep the portal's document/board URLs reserved, including links with reader-only options.
  if (!apps || cardKindOf(target, config) !== null) return null;
  try {
    const url = new URL(target, origin);
    if (url.origin === origin && DOC_PATH_RE.test(url.pathname)) return null;
  } catch {
    return null;
  }
  let found: IBoardPlace | null = null;
  for (const { app, view, slug } of declaredObjectPlaces(target, apps)) {
    if (app.muted || app.off || app.consent || (app.state !== undefined && app.state !== 'ready')) continue;
    if (found && (found.app !== app.id || found.view !== view.id || found.slug !== slug)) return null;
    found = { app: app.id, view: view.id, slug };
  }
  return found;
};
