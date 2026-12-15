// Board state controls over the preview. The sidebar uses the same controls and board offers.
import { useLayoutEffect, useRef, type KeyboardEvent, type PointerEvent as ReactPointerEvent } from 'react';
import SettingsTab, { type ISettingsTabProps } from '@/next/features/designly/panel/settings-tab';
import { TWEAKS_MIN_H, keepTweaksHeight, readTweaksHeight } from '@/next/features/designly/tweaks-height';
import type { IPoint } from '@/next/features/designly/site-drag';
import Icon from '@/next/ui/icon';
import type { TPresenceState } from '@/next/ui/presence';
import { t } from '@/next/i18n';

export interface ISiteTweaksProps extends ISettingsTabProps {
  /** `closing` while the panel leaves. */
  state: TPresenceState;
  /** Where the person moved it, in the browser's pixels; null while it stands in its own place. */
  pos: IPoint | null;
  onClose: () => void;
  /** The head takes the pointer: the panel moves with it. */
  onGrab?: (event: ReactPointerEvent<HTMLElement>) => void;
}

const KEY_STEP = 24;

const SiteTweaks = ({
  state,
  pos,
  onClose,
  onGrab,
  controls,
  onChange,
  onReset,
  speed,
}: ISiteTweaksProps) => {
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || !pos) return;
    el.style.setProperty('--tx', `${pos.x}px`);
    el.style.setProperty('--ty', `${pos.y}px`);
  }, [pos]);
  const setHeight = (height: number | null) => {
    const el = ref.current;
    if (height === null) el?.style.removeProperty('--th');
    else el?.style.setProperty('--th', `${Math.max(TWEAKS_MIN_H, height)}px`);
  };
  useLayoutEffect(() => setHeight(readTweaksHeight()), []);
  // The panel takes the height that fits, so what is kept is what it came to.
  const keepHeight = () => keepTweaksHeight(ref.current?.offsetHeight ?? null);
  const resetHeight = () => {
    setHeight(null);
    keepTweaksHeight(null);
  };
  const dragHeight = (event: ReactPointerEvent<HTMLElement>) => {
    const el = ref.current;
    if (event.button !== 0 || !el) return;
    event.preventDefault();
    const grip = event.currentTarget;
    const from = event.clientY;
    const height = el.offsetHeight;
    let moved = false;
    grip.setPointerCapture(event.pointerId);
    grip.onpointermove = (move) => {
      moved ||= Math.abs(move.clientY - from) > 2;
      if (moved) setHeight(height + move.clientY - from);
    };
    grip.onlostpointercapture = () => {
      grip.onpointermove = null;
      grip.onlostpointercapture = null;
      if (moved) keepHeight();
    };
  };
  const keyHeight = (event: KeyboardEvent<HTMLElement>) => {
    const step = { ArrowUp: -KEY_STEP, ArrowDown: KEY_STEP }[event.key];
    if (step === undefined || !ref.current) return;
    event.preventDefault();
    setHeight(ref.current.offsetHeight + step);
    keepHeight();
  };
  const closeRef = useRef<HTMLButtonElement>(null);
  useLayoutEffect(() => {
    const dialog = ref.current;
    const trigger = document.activeElement;
    // A mobile menu item disappears once it opens the sheet. Its menu button stays in the bar.
    const menuButton = dialog?.closest('.hx-browser')?.querySelector<HTMLElement>('.hx-browser__more');
    closeRef.current?.focus({ preventScroll: true });
    return () => {
      if (document.activeElement !== document.body && !dialog?.contains(document.activeElement)) return;
      const target = trigger instanceof HTMLElement && trigger.isConnected ? trigger : menuButton;
      target?.focus({ preventScroll: true });
    };
  }, []);
  return (
    <div
      ref={ref}
      className="hx-tweaks"
      data-state={state}
      data-moved={pos !== null}
      inert={state === 'closing'}
      onKeyDown={(event) => {
        if (event.key === 'Escape') {
          event.stopPropagation();
          onClose();
        }
      }}
      role="dialog"
      aria-label={t('next.site.tweaks.title')}
    >
      <div
        className="hx-tweaks__head"
        title={onGrab ? t('next.site.tweaks.move') : undefined}
        onPointerDown={onGrab}
      >
        <span className="hx-tweaks__title">{t('next.site.tweaks.title')}</span>
        <span className="hx-spacer" />
        <button
          ref={closeRef}
          type="button"
          className="hx-head-btn"
          aria-label={t('next.site.tweaks.close')}
          onClick={onClose}
        >
          <Icon name="x" size="sm" />
        </button>
      </div>
      <div className="hx-tweaks__body">
        <SettingsTab controls={controls} onChange={onChange} onReset={onReset} speed={speed} />
      </div>
      <div
        className="hx-tweaks__grip"
        role="separator"
        aria-orientation="horizontal"
        aria-label={t('next.site.tweaks.height')}
        title={t('next.site.tweaks.height')}
        tabIndex={0}
        onPointerDown={dragHeight}
        onDoubleClick={resetHeight}
        onKeyDown={keyHeight}
      />
    </div>
  );
};

export default SiteTweaks;
