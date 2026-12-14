import { Component, type ReactNode, useEffect, useState } from 'react';

// Keep this in the entry bundle: a failed lazy import must not need another chunk to show recovery.
export function Startup({ failed = false }: { failed?: boolean }) {
  const [slow, setSlow] = useState(false);
  useEffect(() => {
    if (failed) return;
    const timer = setTimeout(() => setSlow(true), 15000);
    return () => clearTimeout(timer);
  }, [failed]);
  const ru = document.documentElement.lang.startsWith('ru');
  const title = failed
    ? ru
      ? 'Не удалось открыть приложение'
      : 'Could not open the app'
    : slow
      ? ru
        ? 'Загрузка занимает больше времени, чем обычно'
        : 'Loading is taking longer than usual'
      : ru
        ? 'Загрузка…'
        : 'Loading…';
  return (
    <div
      role={failed ? 'alert' : 'status'}
      style={{
        display: 'grid',
        placeContent: 'center',
        justifyItems: 'center',
        gap: 16,
        minHeight: '100dvh',
        padding: 24,
        textAlign: 'center',
        color: 'CanvasText',
        background: 'Canvas',
        fontFamily: 'Inter, system-ui, sans-serif',
      }}
    >
      <strong>{title}</strong>
      {(slow || failed) && (
        <button
          type="button"
          style={{
            padding: '10px 18px',
            borderRadius: 10,
            background: 'CanvasText',
            color: 'Canvas',
            cursor: 'pointer',
          }}
          onClick={() => window.location.reload()}
        >
          {ru ? 'Обновить страницу' : 'Reload page'}
        </button>
      )}
    </div>
  );
}

export class StartupBoundary extends Component<{ children: ReactNode }> {
  state = { failed: false };
  static getDerivedStateFromError() {
    return { failed: true };
  }
  render() {
    return this.state.failed ? <Startup failed /> : this.props.children;
  }
}
