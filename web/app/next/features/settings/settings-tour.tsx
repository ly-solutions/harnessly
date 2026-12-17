// A short, repeatable introduction to Settings. It points at the real controls without changing the route.
import { Dialog } from '@base-ui/react/dialog';
import { useEffect, useLayoutEffect, useRef, useState, type RefObject } from 'react';
import { placeCard } from '@/next/features/tour/model';
import { t } from '@/next/i18n';
import type { SettingsSection } from '@/next/routes/routes';
import { useTour } from '@/next/stores/tour';
import { Button } from '@/next/ui/button';
import Icon from '@/next/ui/icon';
import { usePortalContainer } from '@/next/ui/portal';
import { usePhone } from '@/next/ui/use-media';
import '@/next/styles/settings-tour.css';

const SEEN = 'hx:settings-tour:1';
const SETTLE_MS = 700;
const SECTIONS = ['models', 'connections', 'env', 'hosts'] as const;
type Step = (typeof SECTIONS)[number] | 'assistant' | 'intro' | 'outro';

interface ISettingsTourProps {
  root: RefObject<HTMLElement | null>;
  atRoot: boolean;
  hidden: readonly SettingsSection[];
  hasIsland: boolean;
  onLearn: () => void;
}

const seen = () => {
  try {
    return localStorage.getItem(SEEN) === '1';
  } catch {
    // When storage is blocked leave the tour available from its button.
    return true;
  }
};

const markSeen = () => {
  try {
    localStorage.setItem(SEEN, '1');
  } catch {
    // The manual tour also works in a restricted browser.
  }
};

/** Keep the target clear of the sticky heading and, on a phone, the sheet below the list. */
const useTourPosition = (root: ISettingsTourProps['root'], step: Step | null, phone: boolean) => {
  const ring = useRef<HTMLDivElement>(null);
  const popupRef = useRef<HTMLDivElement>(null);
  const open = step !== null;

  useLayoutEffect(() => {
    const nav = root.current?.querySelector<HTMLElement>('.hx-set__nav');
    if (!open || !nav) return;
    const before = nav.scrollTop;
    return () => {
      nav.scrollTop = before;
    };
  }, [open, root]);

  useLayoutEffect(() => {
    const popup = popupRef.current;
    const box = root.current;
    const nav = box?.querySelector<HTMLElement>('.hx-set__nav');
    const head = nav?.querySelector('.hx-set__nav-head');
    const highlight = ring.current;
    if (!popup || !box || !step || !nav || !head || !highlight) return;
    const assistant = step === 'assistant';
    const target = assistant
      ? (box.querySelector('.hx-isle .hx-fold') ?? box.querySelector('.hx-set__isle'))
      : nav.querySelector(`.hx-set__nav-item[data-id="${step}"]`)?.closest('.hx-set__nav-row');
    if (!target) return;

    const measure = () => {
      const w = popup.offsetWidth;
      const h = popup.offsetHeight;
      if (!assistant) {
        const top = head.getBoundingClientRect().bottom + 10;
        const bottom = nav.getBoundingClientRect().bottom - 16 - (phone ? h : 0);
        if (phone) nav.style.paddingBottom = `${h + 20}px`;
        const row = target.getBoundingClientRect();
        if (row.top < top) nav.scrollTop -= top - row.top;
        else if (row.bottom > bottom) nav.scrollTop += row.bottom - bottom;
      }
      const rect = target.getBoundingClientRect();
      const pad = phone ? 3 : 6;
      highlight.style.left = `${rect.left - pad}px`;
      highlight.style.top = `${rect.top - pad}px`;
      highlight.style.width = `${rect.width + 2 * pad}px`;
      highlight.style.height = `${rect.height + 2 * pad}px`;

      // On phones, navigation tips are bottom sheets. The final tip sits above the field on every screen.
      if (phone && !assistant) return;
      const targetBox = { x: rect.left, y: rect.top, w: rect.width + pad, h: rect.height };
      const viewport = { w: window.innerWidth, h: window.innerHeight };
      const pos = assistant
        ? { x: rect.left + (rect.width - w) / 2, y: Math.max(12, rect.top - h - 16), side: 'above' }
        : placeCard(targetBox, { w, h }, viewport);
      popup.style.setProperty('--step-x', `${Math.round(pos.x)}px`);
      popup.style.setProperty('--step-y', `${Math.round(pos.y)}px`);
      popup.style.setProperty('--step-tip', `${Math.round(rect.top + rect.height / 2 - pos.y)}px`);
      popup.dataset.side = pos.side;
    };
    measure();
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(measure);
    observer?.observe(popup);
    observer?.observe(target);
    // Providers and machines can arrive after the tour starts and move the next group.
    nav.querySelectorAll('.hx-set__nav-group').forEach((group) => observer?.observe(group));
    window.addEventListener('resize', measure);
    return () => {
      observer?.disconnect();
      window.removeEventListener('resize', measure);
      nav.style.removeProperty('padding-bottom');
      delete popup.dataset.side;
    };
  }, [root, step, phone]);
  return { ring, popupRef };
};

const SettingsTour = ({ root, atRoot, hidden, hasIsland, onLearn }: ISettingsTourProps) => {
  const container = usePortalContainer();
  const phone = usePhone();
  const lesson = useTour().track;
  const [index, setIndex] = useState<number | null>(null);
  const next = useRef<HTMLButtonElement>(null);
  const steps: Step[] = SECTIONS.filter((section) => !hidden.includes(section));
  if (hasIsland) steps.push('assistant');
  const step = index === null ? null : index === 0 ? 'intro' : (steps[index - 1] ?? 'outro');
  const centered = step === 'intro' || step === 'outro';
  const { ring, popupRef } = useTourPosition(root, step, phone);

  // Let a direct section link and a lesson such as Safe take the person straight to their destination.
  useEffect(() => {
    if (!atRoot || lesson || seen()) return;
    let timer: number;
    const offer = () => {
      if (seen()) return;
      if (document.hidden || document.querySelector('[role="dialog"], [role="menu"], [role="listbox"]')) {
        timer = window.setTimeout(offer, SETTLE_MS);
        return;
      }
      markSeen();
      setIndex(0);
    };
    timer = window.setTimeout(offer, SETTLE_MS);
    return () => window.clearTimeout(timer);
  }, [atRoot, lesson]);

  if (lesson) return null;

  const close = () => setIndex(null);
  const advance = () => {
    if (step === 'outro') {
      close();
      onLearn();
    } else if (index !== null) setIndex(index + 1);
  };

  return (
    <Dialog.Root
      open={index !== null}
      onOpenChange={(open) => {
        if (open) markSeen();
        setIndex(open ? 0 : null);
      }}
    >
      <Dialog.Trigger
        className="hx-head-btn hx-set__learn"
        data-step={step ?? undefined}
        aria-label={t('next.settingsTour.start')}
        data-tip={t('next.settingsTour.start')}
      >
        <Icon name="graduation-cap" />
      </Dialog.Trigger>
      <Dialog.Portal container={container ?? undefined}>
        <Dialog.Backdrop className="hx-set-tour__scrim" data-centered={centered}>
          {!centered && <div ref={ring} className="hx-set-tour__ring" />}
        </Dialog.Backdrop>
        <Dialog.Popup
          ref={popupRef}
          className="hx-set-tour"
          initialFocus={next}
          data-step={step}
          data-centered={centered}
          onKeyDown={(e) => {
            if (e.altKey || e.ctrlKey || e.metaKey || index === null) return;
            if (e.key === 'ArrowLeft' && index > 0) setIndex(index - 1);
            else if (e.key === 'ArrowRight' && step !== 'outro') advance();
            else return;
            e.preventDefault();
          }}
        >
          <div className="hx-set-tour__inner">
            {centered && (
              <span className="hx-set-tour__icon">
                <Icon name={step === 'intro' ? 'sparkles' : 'graduation-cap'} />
              </span>
            )}
            <div aria-live="polite" aria-atomic="true">
              {!centered && index !== null && (
                <span className="hx-set-tour__count">
                  {t('next.settingsTour.count', { n: index, total: steps.length })}
                </span>
              )}
              <Dialog.Title className="hx-set-tour__title">
                {t(`next.settingsTour.${step}.title`)}
              </Dialog.Title>
              <Dialog.Description className="hx-set-tour__text">
                {t(`next.settingsTour.${step}.body`)}
              </Dialog.Description>
            </div>
            <div className="hx-set-tour__actions">
              {!centered && index !== null && (
                <div className="hx-set-tour__dots" aria-hidden="true">
                  {steps.map((key, i) => (
                    <i key={key} data-on={i < index} />
                  ))}
                </div>
              )}
              <Button size="sm" onClick={close} variant="ghost">
                {centered ? t('next.settingsTour.later') : t('next.tour.skip')}
              </Button>
              <Button ref={next} size="sm" onClick={advance} variant="primary">
                {step === 'intro'
                  ? t('next.settingsTour.show')
                  : step === 'outro'
                    ? t('next.tour.all')
                    : index === steps.length
                      ? t('next.settingsTour.done')
                      : t('next.tour.next')}
              </Button>
            </div>
          </div>
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
};

export default SettingsTour;
