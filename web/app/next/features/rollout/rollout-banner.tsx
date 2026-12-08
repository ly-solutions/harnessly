// «Идёт обновление — возможны перебои с подключением к машинам»: the same pill as «Нет связи» (.hx-net), at the top of
// the window, while the hub says a rollout is under way; «Обновление завершено» for a moment, then it leaves by itself.
// No versions, no states of the machines: the person needs to know why things blink, and that it ends.
// A swipe up (finger or mouse) puts it away for this rollout: the spinning mark by the product's name stays
// (features/sidebar/rollout-mark.tsx), so the person still knows it is under way.
import { useEffect, useRef } from 'react';
import { createPortal } from 'react-dom';
import Icon from '@/next/ui/icon';
import { usePortalContainer } from '@/next/ui/portal';
import { usePresence } from '@/next/ui/presence';
import { t } from '@/next/i18n';
import {
  hideRollout,
  ROLLOUT,
  useRollout,
  useRolloutHidden,
  watchRollout,
} from '@/next/features/rollout/rollout';
import '@/next/styles/connection.css';

const EXIT_MS = 320;
/** How far up a drag or trackpad swipe puts the pill away, px. */
const SWIPE_PX = 24;
const WHEEL_RESET_MS = 250;

const RolloutBanner = () => {
  useEffect(() => watchRollout(), []);
  const container = usePortalContainer();
  const phase = useRollout();
  const hidden = useRolloutHidden();
  const { value, state } = usePresence(phase === ROLLOUT.idle || hidden ? null : phase, EXIT_MS);
  const drag = useRef<{ id: number; y: number } | null>(null);
  const wheel = useRef<{ sum: number; timer: ReturnType<typeof setTimeout> | null }>({ sum: 0, timer: null });
  const host = container?.current;
  if (!value || !host) return null;
  const done = value === ROLLOUT.done;
  let shown = done ? 'back' : 'retry';
  if (state === 'closing') shown = 'closing';

  return createPortal(
    <div
      className="hx-net"
      role="status"
      aria-live="polite"
      data-kind="rollout"
      data-state={shown}
      title={done ? undefined : t('next.rollout.swipe')}
      onPointerDown={(event) => {
        if (done) return;
        drag.current = { id: event.pointerId, y: event.clientY };
        event.currentTarget.setPointerCapture?.(event.pointerId);
      }}
      onPointerMove={(event) => {
        const d = drag.current;
        if (!d || d.id !== event.pointerId) return;
        const dy = Math.min(0, event.clientY - d.y);
        event.currentTarget.style.setProperty('--hx-swipe', `${dy}px`);
      }}
      onPointerUp={(event) => {
        const d = drag.current;
        drag.current = null;
        event.currentTarget.style.removeProperty('--hx-swipe');
        if (d && d.id === event.pointerId && event.clientY - d.y <= -SWIPE_PX) hideRollout();
      }}
      onPointerCancel={(event) => {
        drag.current = null;
        event.currentTarget.style.removeProperty('--hx-swipe');
      }}
      onWheel={(event) => {
        if (done || Math.abs(event.deltaY) < Math.abs(event.deltaX)) return;
        const w = wheel.current;
        if (w.timer) clearTimeout(w.timer);
        w.sum += event.deltaY;
        w.timer = setTimeout(() => {
          w.sum = 0;
          w.timer = null;
        }, WHEEL_RESET_MS);
        if (Math.abs(w.sum) >= SWIPE_PX) {
          w.sum = 0;
          if (w.timer) clearTimeout(w.timer);
          w.timer = null;
          hideRollout();
        }
      }}
    >
      <span key={value} className="hx-net__in">
        <Icon name={done ? 'check' : 'loader-circle'} size="sm" className="hx-net__icon" />
        <span className="hx-net__text">{t(done ? 'next.rollout.done' : 'next.rollout.active')}</span>
        {!done && (
          <button
            type="button"
            className="hx-net__x"
            aria-label={t('next.rollout.hide')}
            onPointerDown={(event) => event.stopPropagation()}
            onClick={hideRollout}
          >
            <Icon name="x" size="sm" />
          </button>
        )}
      </span>
    </div>,
    host,
  );
};

export default RolloutBanner;
