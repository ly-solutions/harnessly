// Compact inline preview of the chat's built-in browser inside the feed: streams frames read-only while the agent
// is working in the browser, freezes the last seen frame once the run ends, and opens the full browser tab in the
// right sidebar on click.
import { memo, useContext, useEffect, useRef, useState } from 'react';
import { ImageHost } from '@/next/features/chat/image-card';
import type { ToolEntry } from '@/next/features/chat/types';
import { focusAgentBrowser } from '@/next/features/browser/open-in-agent-browser';
import { runtimeSocket } from '@/next/core/net/machine';
import {
  parseBrowserFrame,
  parseBrowserMessage,
  type IBrowserTab,
} from '@/next/features/pane/agent-browser-frame';
import Icon from '@/next/ui/icon';
import { t } from '@/next/i18n';

const BROWSER_TOOL_RE = /^chrome_/i;
const MAX_CACHED_FRAMES = 32;
const SNAPSHOT_INTERVAL_MS = 1200;

interface ICachedPreview {
  frame: string | null;
  title: string | null;
  url: string | null;
}

const previewCache = new Map<string, ICachedPreview>();

function cachePreview(key: string, entry: ICachedPreview): void {
  if (previewCache.has(key)) previewCache.delete(key);
  previewCache.set(key, entry);
  while (previewCache.size > MAX_CACHED_FRAMES) {
    const oldest = previewCache.keys().next().value;
    if (oldest !== undefined) previewCache.delete(oldest);
  }
}

/** Tests clear the module-level snapshot cache between runs. */
export function clearBrowserPreviewCache(): void {
  previewCache.clear();
}

/** True for built-in agent browser MCP tool calls (chrome_open, chrome_click, chrome_snapshot, …). */
export const isBrowserTool = (entry: ToolEntry): boolean =>
  BROWSER_TOOL_RE.test(entry.tool.replace(/^mcp__\w+__/, ''));

const hostOf = (raw: string | null): string | null => {
  if (!raw) return null;
  try {
    const parsed = new URL(raw);
    return parsed.hostname.replace(/^www\./, '') || null;
  } catch {
    return null;
  }
};

const activeTabOf = (tabs: IBrowserTab[], current: string, agentTab: string): IBrowserTab | null =>
  tabs.find((tab) => tab.id === agentTab) ?? tabs.find((tab) => tab.id === current) ?? tabs.at(-1) ?? null;

const latestSummary = (tools: ToolEntry[]): string => {
  for (let i = tools.length - 1; i >= 0; i--) {
    const text = tools[i].summary.trim();
    if (text) return text;
  }
  return '';
};

interface IBrowserCardProps {
  tools: ToolEntry[];
  /** True while the turn is active and this card represents the current browser work. */
  live: boolean;
}

const BrowserCard = ({ tools, live }: IBrowserCardProps) => {
  const host = useContext(ImageHost);
  const cacheKey = host ? `${host.conv}:${tools[0]?.id ?? ''}` : '';
  const initial = cacheKey ? previewCache.get(cacheKey) : undefined;
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const [framed, setFramed] = useState(false);
  const [snapshot, setSnapshot] = useState<string | null>(initial?.frame ?? null);
  const [tabTitle, setTabTitle] = useState<string | null>(initial?.title ?? null);
  const [tabUrl, setTabUrl] = useState<string | null>(initial?.url ?? null);

  const metaRef = useRef<{ title: string | null; url: string | null; frame: string | null }>({
    title: initial?.title ?? null,
    url: initial?.url ?? null,
    frame: initial?.frame ?? null,
  });

  const url =
    host && live
      ? runtimeSocket(`/api/agent-browser?conv=${encodeURIComponent(host.conv)}`, host.machine)
      : null;

  useEffect(() => {
    if (!url || !cacheKey) return;
    let gone = false;
    let generation = -1;
    let drawing = false;
    let waiting: ArrayBuffer | null = null;
    let lastSnapAt = 0;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let ws: WebSocket | null = null;

    const captureCanvas = (force: boolean) => {
      const el = canvasRef.current;
      if (!el || el.width === 0 || el.height === 0) return;
      const now = Date.now();
      if (!force && now - lastSnapAt < SNAPSHOT_INTERVAL_MS) return;
      lastSnapAt = now;
      try {
        const dataUrl = el.toDataURL('image/jpeg', 0.72);
        metaRef.current.frame = dataUrl;
        cachePreview(cacheKey, { ...metaRef.current });
        if (!gone) setSnapshot(dataUrl);
      } catch {
        // Ignore security/encoding errors in headless/jsdom environments.
      }
    };

    const draw = (data: ArrayBuffer) => {
      if (drawing) {
        waiting = data;
        return;
      }
      const frame = parseBrowserFrame(data);
      if (!frame || frame.gen !== generation) return;
      if (typeof createImageBitmap !== 'function') return;
      drawing = true;
      void createImageBitmap(frame.jpeg)
        .then((bitmap) => {
          try {
            const el = canvasRef.current;
            if (gone || frame.gen !== generation || !el) return;
            el.width = bitmap.width;
            el.height = bitmap.height;
            el.getContext('2d')?.drawImage(bitmap, 0, 0);
            setFramed(true);
            captureCanvas(false);
          } finally {
            bitmap.close();
          }
        })
        .catch(() => undefined)
        .finally(() => {
          drawing = false;
          const next = waiting;
          waiting = null;
          if (next && !gone) draw(next);
        });
    };

    const open = () => {
      generation = -1;
      waiting = null;
      const socket = new WebSocket(url);
      ws = socket;
      socket.binaryType = 'arraybuffer';
      socket.onmessage = (event: MessageEvent<string | ArrayBuffer>) => {
        if (gone || ws !== socket) return;
        if (typeof event.data !== 'string') {
          draw(event.data);
          return;
        }
        const m = parseBrowserMessage(event.data);
        if (!m || m.t !== 'tabs') return;
        if (m.gen !== generation) generation = m.gen;
        const active = activeTabOf(m.tabs, m.current, m.agentTab);
        if (active) {
          const nextTitle = active.title?.trim() || null;
          const nextUrl = active.url?.trim() || null;
          metaRef.current.title = nextTitle;
          metaRef.current.url = nextUrl;
          cachePreview(cacheKey, { ...metaRef.current });
          setTabTitle(nextTitle);
          setTabUrl(nextUrl);
        }
      };
      socket.onclose = (event) => {
        if (gone) return;
        retry = setTimeout(open, event?.code === 1012 ? 0 : 2500);
      };
    };

    open();
    return () => {
      captureCanvas(true);
      gone = true;
      clearTimeout(retry);
      ws?.close();
      ws = null;
    };
  }, [url, cacheKey]);

  const summary = latestSummary(tools);
  const full = tools.some(
    (entry) =>
      /chrome_(open|navigate|request_login)$/.test(entry.tool) &&
      entry.output?.text.includes('RUNTIME_BROWSER_MAX_TABS: browser profile full'),
  );
  const action = t(full ? 'next.browserCard.manage' : 'next.browserCard.open');
  const title = full ? t('next.browserCard.full') : tabTitle || summary || t('next.browserCard.subtitle');
  const domain = hostOf(tabUrl);
  const subtitle = full
    ? action
    : domain
      ? `${domain} · ${t('next.browserCard.subtitle')}`
      : t('next.browserCard.subtitle');
  const showViewport = !full && (live || snapshot !== null);
  const hasError = tools.some((entry) => entry.ok === false);

  const onOpen = () => {
    if (!host) return;
    focusAgentBrowser(host.machine, host.conv, full);
  };

  return (
    <button
      type="button"
      className="hx-bcard"
      data-live={live ? 'true' : undefined}
      data-err={hasError ? 'true' : undefined}
      onClick={onOpen}
      disabled={!host}
      aria-label={`${title} — ${action}`}
    >
      <span className="hx-bcard__head">
        <span className="hx-bcard__ico" aria-hidden="true">
          <Icon name="agent-browser" />
          <span className="hx-bcard__dot" />
        </span>
        <span className="hx-bcard__meta">
          <span className="hx-bcard__title">{title}</span>
          <span className="hx-bcard__sub">{subtitle}</span>
        </span>
        <span className="hx-bcard__open" title={action} aria-hidden="true">
          <Icon name="panel-right" size="sm" />
        </span>
      </span>
      {showViewport && (
        <span className="hx-bcard__view" data-ready={framed || snapshot ? 'true' : undefined}>
          {live ? (
            <>
              <canvas ref={canvasRef} className="hx-bcard__canvas" />
              {!framed && snapshot && <img src={snapshot} alt="" className="hx-bcard__img" />}
              {!framed && !snapshot && (
                <span className="hx-bcard__wait">{t('next.browserCard.connecting')}</span>
              )}
            </>
          ) : (
            snapshot && <img src={snapshot} alt="" className="hx-bcard__img" />
          )}
        </span>
      )}
    </button>
  );
};

export default memo(BrowserCard);
