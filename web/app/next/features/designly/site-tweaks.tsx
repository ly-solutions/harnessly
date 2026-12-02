// Page settings over the preview. The sidebar draws the same controls and receives the same board offers.
import { useLayoutEffect, useRef, type PointerEvent as ReactPointerEvent } from 'react';
import SettingsTab, { type ISettingsTabProps } from '@/next/features/designly/panel/settings-tab';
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

const SiteTweaks = ({ controls, state, pos, onChange, onReset, onClose, onGrab }: ISiteTweaksProps) => {
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || !pos) return;
    el.style.setProperty('--tx', `${pos.x}px`);
    el.style.setProperty('--ty', `${pos.y}px`);
  }, [pos]);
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
        <SettingsTab controls={controls} onChange={onChange} onReset={onReset} />
      </div>
    </div>
  );
};

export default SiteTweaks;
