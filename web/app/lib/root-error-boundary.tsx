import { Component, type ErrorInfo, type ReactNode } from 'react';
import { isChunkLoadError, tryReloadForStaleChunk } from './stale-chunks';

declare global {
  interface Window {
    __hlBootDone?: () => void;
  }
}

interface IProps {
  children: ReactNode;
}

interface IState {
  error: Error | null;
  clearing: boolean;
}

const isRu = (): boolean =>
  typeof document !== 'undefined' && (document.documentElement.lang || '').toLowerCase().startsWith('ru');

const clearCachesAndReload = async (): Promise<void> => {
  try {
    if ('serviceWorker' in navigator) {
      const regs = await navigator.serviceWorker.getRegistrations();
      await Promise.all(regs.map((r) => r.unregister().catch(() => undefined)));
    }
  } catch {
    // ignore
  }
  try {
    if (typeof caches !== 'undefined') {
      const names = await caches.keys();
      await Promise.all(names.map((n) => caches.delete(n).catch(() => undefined)));
    }
  } catch {
    // ignore
  }
  window.location.reload();
};

/**
 * Top-level error boundary for both the hub UI and the workspace UI.
 * Prevents an uncaught render or lazy-chunk failure from unmounting #root into a blank dark screen.
 * Uses inline styles so it stays readable even if CSS chunks failed to load.
 */
export class RootErrorBoundary extends Component<IProps, IState> {
  state: IState = { error: null, clearing: false };

  static getDerivedStateFromError(error: Error): IState {
    return { error, clearing: false };
  }

  componentDidCatch(error: Error, info: ErrorInfo): void {
    window.__hlBootDone?.();
    console.error('[harnessly] root render error:', error, info.componentStack);
    if (isChunkLoadError(error)) {
      tryReloadForStaleChunk();
    }
  }

  render(): ReactNode {
    const { error, clearing } = this.state;
    if (!error) return this.props.children;
    const ru = isRu();
    const dark =
      typeof document !== 'undefined' &&
      (document.documentElement.classList.contains('dark') ||
        document.documentElement.dataset.theme === 'dark');
    const bg = dark ? '#0b0b0d' : '#fcfbf7';
    const surface = dark ? '#16161a' : '#ffffff';
    const ink = dark ? '#f2f2ee' : '#14161a';
    const muted = dark ? '#9a9aa6' : '#5c606a';
    const border = dark ? 'rgba(255,255,255,0.12)' : 'rgba(20,22,26,0.12)';

    return (
      <div
        role="alert"
        style={{
          minHeight: '100dvh',
          display: 'grid',
          placeItems: 'center',
          padding: '24px',
          background: bg,
          color: ink,
          fontFamily: 'system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif',
        }}
      >
        <div
          style={{
            maxWidth: '420px',
            width: '100%',
            padding: '24px',
            borderRadius: '16px',
            background: surface,
            border: `1px solid ${border}`,
            display: 'grid',
            gap: '14px',
          }}
        >
          <div style={{ fontSize: '18px', fontWeight: 600 }}>
            {ru ? 'Не удалось открыть страницу' : "Couldn't open the page"}
          </div>
          <div style={{ fontSize: '14px', lineHeight: 1.5, color: muted }}>
            {ru
              ? 'Произошла ошибка при загрузке интерфейса — такое бывает во время обновления версии. Попробуйте обновить страницу.'
              : 'Something went wrong while loading the interface — this can happen during a version update. Try reloading the page.'}
          </div>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: '8px', marginTop: '4px' }}>
            <button
              type="button"
              onClick={() => window.location.reload()}
              style={{
                padding: '9px 16px',
                borderRadius: '10px',
                border: 'none',
                background: dark ? '#d4ff3a' : '#14161a',
                color: dark ? '#0b0b0d' : '#fcfbf7',
                fontSize: '14px',
                fontWeight: 600,
                cursor: 'pointer',
              }}
            >
              {ru ? 'Обновить страницу' : 'Reload page'}
            </button>
            <button
              type="button"
              disabled={clearing}
              onClick={() => {
                this.setState({ clearing: true });
                void clearCachesAndReload();
              }}
              style={{
                padding: '9px 14px',
                borderRadius: '10px',
                border: `1px solid ${border}`,
                background: 'transparent',
                color: ink,
                fontSize: '14px',
                cursor: clearing ? 'wait' : 'pointer',
                opacity: clearing ? 0.6 : 1,
              }}
            >
              {clearing
                ? ru
                  ? 'Сбрасываем кэш…'
                  : 'Clearing cache…'
                : ru
                  ? 'Сбросить кэш и обновить'
                  : 'Clear cache & reload'}
            </button>
          </div>
          {error.message ? (
            <details style={{ fontSize: '12px', color: muted }}>
              <summary style={{ cursor: 'pointer' }}>{ru ? 'Подробности' : 'Details'}</summary>
              <pre
                style={{
                  marginTop: '8px',
                  whiteSpace: 'pre-wrap',
                  wordBreak: 'break-word',
                  fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
                  fontSize: '11px',
                }}
              >
                {error.message}
              </pre>
            </details>
          ) : null}
        </div>
      </div>
    );
  }
}
