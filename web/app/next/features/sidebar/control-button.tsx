import { useEffect, useState } from 'react';
import { t } from '@/next/i18n';
import { nativeShellNow } from '@/next/lib/native/native';
import Icon from '@/next/ui/icon';
import { toast } from '@/next/ui/toast';

const openControl = (op: 'control.show' | 'control.options' | 'control.listen') => {
  void nativeShellNow()
    ?.call('desktop.call', { op, args: {} })
    .catch(() => toast(t('next.settings.desktop.failed'), { tone: 'error' }));
};

const ControlButton = ({ shared }: { shared?: boolean | null }) => {
  const [own, setOwn] = useState<boolean | null>(null);
  useEffect(() => {
    // The shared rail already subscribes. A per-server rail only needs this one bit.
    if (shared !== undefined) return;
    const native = nativeShellNow();
    if (!native?.has('desktop.call')) return;
    let stale = false;
    const receive = (raw: unknown) => {
      const value = raw && typeof raw === 'object' && 'handsFree' in raw ? raw.handsFree : null;
      setOwn(typeof value === 'boolean' ? value : null);
    };
    const stop = native.on('desktop.state', (raw) => {
      stale = true;
      receive(raw);
    });
    void native
      .call('desktop.call', { op: 'state', args: {} })
      .then((raw) => {
        if (!stale) receive(raw);
      })
      .catch(() => undefined);
    return () => {
      stale = true;
      stop();
    };
  }, [shared]);
  const listening = shared === undefined ? own : shared;
  const label =
    listening === null
      ? t('next.sidebar.control')
      : listening
        ? t('next.sidebar.stopVoiceCommands')
        : t('next.sidebar.voiceCommands');
  return (
    <button
      type="button"
      className="hx-btn hx-tipped hx-user__bell hx-user__control"
      data-variant="ghost"
      data-size="sm"
      data-shape="icon"
      data-tip={label}
      aria-label={label}
      aria-pressed={listening ?? undefined}
      onClick={() => openControl(listening === null ? 'control.show' : 'control.listen')}
      onContextMenu={(event) => {
        event.preventDefault();
        event.stopPropagation();
        openControl('control.options');
      }}
      onKeyDown={(event) => {
        if (event.key !== 'ContextMenu' && !(event.shiftKey && event.key === 'F10')) return;
        event.preventDefault();
        event.stopPropagation();
        if (!event.repeat) openControl('control.options');
      }}
    >
      <Icon name="square-mouse-pointer" />
      <span className="hx-tip" data-align="end" aria-hidden>
        {label}
      </span>
    </button>
  );
};

export default ControlButton;
