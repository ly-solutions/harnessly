// A link an app on in the chat claims (chat.links of its manifest), alone in its paragraph: the link stays, and the
// app's card view stands under it with the link as its data ({url}, without its query and fragment). A declared pane
// object instead gets a native action. Reading the installed app metadata does not run the view or turn on the app.
import { useContext, type ReactNode } from 'react';
import AppFrame from '@/next/features/app-views/app-frame';
import { useInstalledApps, type IInstalledApp } from '@/next/features/app-views/api';
import { useAppViewHost } from '@/next/features/app-views/host';
import { useConversation } from '@/next/stores/conversations';
import { isDeclaredObjectLink, objectPlaceOf } from '@/next/features/pane/doc-link';
import RefChip, { RefContext } from '@/next/features/chat/ref-chip';
import { cardKindOf } from '@/next/features/chat/link-card';
import { Button } from '@/next/ui/button';
import { t } from '@/next/i18n';

/**
 * Whether a link kind of a manifest (https://<host>/<path>: the host may start with `*.`, which takes the host itself
 * and its subdomains; the path may end with `*`; no path takes every path) names the address.
 */
export const linkMatches = (match: string, href: string): boolean => {
  let url: URL;
  try {
    url = new URL(href);
  } catch {
    return false;
  }
  if (url.protocol !== 'https:' || !match.startsWith('https://')) return false;
  const rest = match.slice('https://'.length);
  const slash = rest.indexOf('/');
  const host = slash === -1 ? rest : rest.slice(0, slash);
  const path = slash === -1 ? null : rest.slice(slash);
  const sub = host.startsWith('*.');
  const base = sub ? host.slice(2) : host;
  if (url.port !== '') return false;
  if (!(url.hostname === base || (sub && url.hostname.endsWith(`.${base}`)))) return false;
  if (path === null) return true;
  return path.endsWith('*') ? url.pathname.startsWith(path.slice(0, -1)) : url.pathname === path;
};

/** What the card is given: the address without its query and fragment, where tokens and sessions ride. */
export const withoutQuery = (href: string): string => {
  try {
    const url = new URL(href);
    return `${url.origin}${url.pathname}`;
  } catch {
    return '';
  }
};

/** The first app on in the chat (in the chat's order) whose link kinds name the address, with the card view. */
export const appForLink = (
  installed: readonly IInstalledApp[],
  on: readonly string[],
  href: string,
): { app: IInstalledApp; view: IInstalledApp['views'][number] } | null => {
  for (const id of on) {
    const app = installed.find((a) => a.id === id);
    const link = app?.links?.find((l) => linkMatches(l.match, href));
    const view = link && app?.views.find((v) => v.id === link.card && v.targets.includes('chat'));
    if (app && view) return { app, view };
  }
  return null;
};

/** The card of the app on in the chat that claims the address, or nothing: the link's own text stays with the caller. */
export const AppLinkCard = ({ href }: { href: string }) => {
  const host = useAppViewHost();
  const on = useConversation(host?.conversation ?? null)?.apps ?? [];
  const { list } = useInstalledApps(host?.machine ?? 'local', 0, host !== null && on.length > 0);
  const found = host && list ? appForLink(list.apps, on, href) : null;
  if (!host || !list || !found) return null;
  return (
    <div className="hx-appcard">
      <AppFrame
        machine={host.machine}
        app={found.app}
        view={found.view}
        target="chat"
        viewPort={list.viewPort}
        conversation={host.conversation}
        data={{ url: withoutQuery(href) }}
        fit
      />
    </div>
  );
};

export const AppLinkParagraph = ({
  href,
  children,
  pasted = false,
}: {
  href: string;
  children: ReactNode;
  pasted?: boolean;
}) => {
  const host = useAppViewHost();
  const { list } = useInstalledApps(host?.machine ?? 'local', 0, host !== null);
  const { onOpen } = useContext(RefContext);
  const place = host && list ? objectPlaceOf(href, list.apps, window.location.origin) : null;
  const app = place ? list?.apps.find(({ id }) => id === place.app) : null;
  const objectLink =
    !!place || (!!list && isDeclaredObjectLink(href, list.apps)) || cardKindOf(href) !== null;
  return (
    <>
      <p>{pasted && objectLink ? <RefChip kind="link" label={href} href={href} /> : children}</p>
      {place && app ? (
        onOpen && (
          <Button size="sm" icon="panel-right" onClick={() => onOpen('link', href, href)}>
            {t('next.appview.openInPane')} · {app.name}
          </Button>
        )
      ) : !pasted && !objectLink ? (
        <AppLinkCard href={href} />
      ) : null}
    </>
  );
};
