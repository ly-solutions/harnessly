// A connected server's card (MCP Apps): the page the server named for its tool's answer, kept by the machine
// when the hub called the tool. It is drawn in a sandbox of its own — an opaque origin (no allow-same-origin), a CSP
// with no network at all — and spoken to by the MCP Apps protocol over postMessage: the handshake with the host's theme
// and tokens, the tool's answer, its height, links and a message to the chat. It calls no tools of its server.
import '@/next/features/app-views/hub-card.css';
import { useEffect, useMemo, useRef, useState } from 'react';
import { platformPath } from '@/next/core/net/machine';
import { runtimeJson } from '@/next/core/net/runtime-json';
import { sendMessage } from '@/next/commands/messages';
import { useAppViewHost } from '@/next/features/app-views/host';
import type { IHubCard } from '@/next/features/app-views/card';
import { t } from '@/next/i18n';

/** The tallest a card is drawn before «Развернуть». */
export const HUB_CARD_MAX = 480;

/** No network, no frames, no forms: the page draws with what it carries. */
export const HUB_CARD_CSP =
  "default-src 'none'; script-src 'unsafe-inline' blob:; style-src 'unsafe-inline'; img-src data: blob:; " +
  "font-src data:; media-src data: blob:; connect-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none'";

/** The host's look under the names MCP Apps knows (its SDK takes no other key in styles.variables). */
export const hostVariables = (): Record<string, string> => {
  const st = getComputedStyle(document.documentElement);
  const v = (name: string) => st.getPropertyValue(name).trim();
  const out: Record<string, string> = {
    '--color-background-primary': v('--hx-bg-raised'),
    '--color-background-secondary': v('--hx-bg-hover'),
    '--color-background-tertiary': v('--hx-bg-active'),
    '--color-background-success': v('--hx-tone-good-soft'),
    '--color-background-danger': v('--hx-tone-bad-soft'),
    '--color-background-warning': v('--hx-tone-warn-soft'),
    '--color-background-info': v('--hx-tone-accent-soft'),
    '--color-text-primary': v('--hx-fg-1'),
    '--color-text-secondary': v('--hx-fg-2'),
    '--color-text-tertiary': v('--hx-fg-3'),
    '--color-text-success': v('--hx-tone-good-fg'),
    '--color-text-danger': v('--hx-tone-bad-fg'),
    '--color-text-warning': v('--hx-tone-warn-fg'),
    '--color-text-info': v('--hx-tone-accent-fg'),
    '--color-border-primary': v('--hx-card-line'),
    '--color-border-secondary': v('--hx-border'),
    '--color-ring-primary': v('--hx-focus'),
    '--border-radius-sm': v('--hx-radius-sm'),
    '--border-radius-md': v('--hx-radius-md'),
    '--border-radius-lg': v('--hx-radius-lg'),
    '--border-radius-xl': v('--hx-radius-xl'),
    '--border-radius-full': v('--hx-radius-full'),
    '--font-sans': v('--hx-font-ui') || getComputedStyle(document.body).fontFamily,
    '--font-mono': v('--hx-font-mono'),
    '--font-weight-normal': v('--hx-weight-regular'),
    '--font-weight-medium': v('--hx-weight-medium'),
    '--font-weight-semibold': v('--hx-weight-semibold'),
    '--shadow-sm': v('--hx-shadow-sm'),
    '--shadow-md': v('--hx-shadow-md'),
  };
  return Object.fromEntries(Object.entries(out).filter(([, value]) => value !== ''));
};

/** The design's own tokens too, for a page written for harnessly (on :root of the card only). */
const hxVariables = (): Record<string, string> => {
  const st = getComputedStyle(document.documentElement);
  return Object.fromEntries(
    [...st].filter((n) => n.startsWith('--hx-')).map((n) => [n, st.getPropertyValue(n).trim()]),
  );
};

const themeOf = (): 'light' | 'dark' =>
  document.documentElement.dataset.theme === 'dark' || document.documentElement.classList.contains('dark')
    ? 'dark'
    : 'light';

/** The page with the CSP first and the host's variables on :root, so a page that only styles follows the theme too. */
export const cardDocument = (html: string, vars: Record<string, string>, theme: string): string => {
  const css = Object.entries(vars)
    .map(([k, v]) => `${k}:${v.replace(/[<>;{}]/g, '')}`)
    .join(';');
  return (
    `<!doctype html><meta http-equiv="Content-Security-Policy" content="${HUB_CARD_CSP}">` +
    `<style>:root{${css};color-scheme:${theme}}html,body{margin:0;background:transparent;` +
    `color:var(--color-text-primary);font-family:var(--font-sans)}</style>` +
    html.replace(/<!doctype[^>]*>/i, '')
  );
};

interface IRpc {
  jsonrpc?: string;
  id?: string | number;
  method?: string;
  params?: Record<string, unknown>;
}

const HubCard = ({ card, page: given }: { card: IHubCard; page?: string }) => {
  const host = useAppViewHost();
  const frame = useRef<HTMLIFrameElement>(null);
  const [page, setPage] = useState<string | null | false>(given ?? null);
  const [height, setHeight] = useState(160);
  const [open, setOpen] = useState(false);
  const machine = host?.machine ?? 'local';
  useEffect(() => {
    if (given !== undefined) return;
    let live = true;
    runtimeJson<{ html: string }>(machine, platformPath(`/mcp-ui-card?id=${card.id}`))
      .then((c) => live && setPage(typeof c.html === 'string' ? c.html : false))
      .catch(() => live && setPage(false));
    return () => {
      live = false;
    };
  }, [machine, card.id, given]);
  const doc = useMemo(
    () => (page ? cardDocument(page, { ...hxVariables(), ...hostVariables() }, themeOf()) : ''),
    [page],
  );
  useEffect(() => {
    const win = () => frame.current?.contentWindow ?? null;
    const post = (msg: Record<string, unknown>) => win()?.postMessage({ jsonrpc: '2.0', ...msg }, '*');
    const context = () => ({
      theme: themeOf(),
      styles: { variables: hostVariables() },
      displayMode: 'inline',
      platform: 'web',
      locale: document.documentElement.lang || 'ru',
    });
    const onMessage = (e: MessageEvent) => {
      if (e.source !== win() || typeof e.data !== 'object' || e.data === null) return;
      const m = e.data as IRpc;
      const answer = (result: unknown) => m.id !== undefined && post({ id: m.id, result });
      const refuse = (message: string) =>
        m.id !== undefined && post({ id: m.id, error: { code: -32601, message } });
      switch (m.method) {
        case 'ui/initialize':
          answer({
            protocolVersion: (m.params?.protocolVersion as string) ?? '2025-06-18',
            hostInfo: { name: 'harnessly', version: '1' },
            hostCapabilities: { openLinks: {}, message: {} },
            hostContext: context(),
          });
          return;
        case 'ui/notifications/initialized':
          post({ method: 'ui/notifications/tool-input', params: { arguments: {} } });
          post({
            method: 'ui/notifications/tool-result',
            params: { content: card.content, structuredContent: card.structuredContent },
          });
          return;
        case 'ui/notifications/size-changed': {
          const h = Number(m.params?.height);
          if (Number.isFinite(h) && h > 0) setHeight(Math.ceil(h));
          return;
        }
        case 'ui/open-link': {
          const url = String(m.params?.url ?? '');
          if (url.startsWith('https://')) {
            window.open(url, '_blank', 'noopener,noreferrer');
            answer({});
          } else refuse('only https links open');
          return;
        }
        case 'ui/message': {
          const parts = Array.isArray(m.params?.content) ? (m.params.content as { text?: string }[]) : [];
          const text = parts
            .map((p) => p.text ?? '')
            .join('\n')
            .trim();
          if (text && host?.conversation) {
            sendMessage(host.machine, { conversationId: host.conversation, text });
            answer({});
          } else refuse('no chat to write to');
          return;
        }
        case 'ping':
          answer({});
          return;
        default:
          refuse('not available in the chat');
      }
    };
    window.addEventListener('message', onMessage);
    // The theme of the page changes: the card hears it as MCP Apps says.
    const obs = new MutationObserver(() =>
      post({ method: 'ui/notifications/host-context-changed', params: context() }),
    );
    obs.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme', 'class'] });
    return () => {
      window.removeEventListener('message', onMessage);
      obs.disconnect();
    };
  }, [card, host]);
  if (page === false) return null;
  const tall = height > HUB_CARD_MAX;
  return (
    <div className="hx-hubcard" data-open={String(open)}>
      <div className="hx-hubcard__from">{[card.connection, card.tool].filter(Boolean).join(' · ')}</div>
      {page === null ? (
        <div className="hx-hubcard__wait" aria-busy="true" />
      ) : (
        <iframe
          ref={frame}
          className="hx-hubcard__frame"
          title={card.tool || 'card'}
          sandbox="allow-scripts"
          referrerPolicy="no-referrer"
          srcDoc={doc}
          style={{ height: open ? height : Math.min(height, HUB_CARD_MAX) }}
        />
      )}
      {tall ? (
        <button type="button" className="hx-hubcard__more" onClick={() => setOpen((o) => !o)}>
          {t(open ? 'next.hubCard.less' : 'next.hubCard.more')}
        </button>
      ) : null}
    </div>
  );
};

export default HubCard;
