// Board states offered by data-props and wrapper boards. Editors share their choices through meta/props.json.
// A viewer can try a state locally. The sidebar and preview overlay render the same controls.
import { Fragment, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { usePortalContainer } from '@/next/ui/portal';
import type { ITweak, TTweakValue } from '@/next/features/designly/page-bridge';
import {
  fitTweak,
  rangeShare,
  rangeStep,
  stepOption,
  tweakChanged,
  tweakGroups,
  tweakKind,
  tweakValueText,
  TWEAK_KIND,
} from '@/next/features/designly/tweaks';
import { ANIM_SPEEDS, setAnimSpeed, useAnimSpeed } from '@/next/features/designly/anim-speed';
import { Skeleton } from '@/next/ui/skeleton';
import Icon from '@/next/ui/icon';
import { t } from '@/next/i18n';
import '@/next/styles/design-side.css';

interface IControlProps {
  tweak: ITweak;
  onChange: (value: TTweakValue) => void;
}

// Keep the segment at its natural width even while hidden. A change to either the row (sidebar
// drag, layout) or the options (labels, fonts) can switch the control in either direction.
const Seg = ({ tweak, onChange }: IControlProps) => {
  const room = useRef<HTMLDivElement>(null);
  const segments = useRef<HTMLDivElement>(null);
  const [overflow, setOverflow] = useState(false);
  useLayoutEffect(() => {
    const box = room.current;
    const strip = segments.current;
    if (!box || !strip) return;
    const measure = () =>
      setOverflow(strip.getBoundingClientRect().width > box.getBoundingClientRect().width);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(box);
    observer.observe(strip);
    return () => observer.disconnect();
  }, []);
  return (
    <div className="hx-ds-options" ref={room}>
      <div className="hx-ds-seg" ref={segments} inert={overflow} role="group" aria-label={tweak.label}>
        {tweak.options.map((o) => (
          <button
            key={String(o.value)}
            type="button"
            aria-pressed={o.value === tweak.value}
            onClick={() => o.value !== tweak.value && onChange(o.value)}
          >
            {o.text}
          </button>
        ))}
      </div>
      {overflow && <Dropdown tweak={tweak} onChange={onChange} />}
    </div>
  );
};

const Dot = ({
  color,
  on,
  label,
  onPick,
}: {
  color: string;
  on: boolean;
  label: string;
  onPick: () => void;
}) => {
  const ref = useRef<HTMLButtonElement>(null);
  useLayoutEffect(() => {
    ref.current?.style.setProperty('--c', color);
  }, [color]);
  return (
    <button
      ref={ref}
      type="button"
      className="hx-ds-dot"
      aria-pressed={on}
      aria-label={label}
      title={label}
      onClick={onPick}
    />
  );
};

const Dots = ({ tweak, onChange }: IControlProps) => (
  <div className="hx-ds-dots">
    {tweak.options.map((o) => (
      <Dot
        key={String(o.value)}
        color={String(o.value)}
        label={o.text}
        on={o.value === tweak.value}
        onPick={() => o.value !== tweak.value && onChange(o.value)}
      />
    ))}
  </div>
);

/** Where the options of a list stand on the screen: under its button, above it when there is no room below, inside
 *  the window. They live over everything (a portal): the panel or the canvas popover that scrolls cannot cut them. */
export const listPlace = (
  button: { left: number; right: number; top: number; bottom: number },
  list: { w: number; h: number },
  view: { w: number; h: number },
) => {
  const below = view.h - button.bottom - 8;
  const above = button.top - 8;
  const up = list.h > below && above > below;
  const h = Math.min(list.h, up ? above : below);
  return {
    left: Math.max(8, Math.min(button.right - list.w, view.w - list.w - 8)),
    top: up ? button.top - 4 - h : button.bottom + 4,
    maxH: Math.max(80, h),
  };
};

/** A list of our own (no native select): the value, and the options under it. */
export const Dropdown = ({ tweak, onChange }: IControlProps) => {
  const [open, setOpen] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  const pop = useRef<HTMLDivElement>(null);
  const host = usePortalContainer()?.current ?? (typeof document === 'undefined' ? null : document.body);
  useLayoutEffect(() => {
    const el = pop.current;
    const at = button.current;
    if (!open || !el || !at) return;
    let frame = 0;
    const place = () => {
      const b = at.getBoundingClientRect();
      const p = listPlace(
        b,
        // With its border: a limit of the content alone would cut the list by the border again every frame.
        { w: el.offsetWidth, h: el.scrollHeight + el.offsetHeight - el.clientHeight },
        { w: window.innerWidth, h: window.innerHeight },
      );
      el.style.setProperty('--x', `${p.left}px`);
      el.style.setProperty('--y', `${p.top}px`);
      el.style.setProperty('--max-h', `${p.maxH}px`);
      frame = requestAnimationFrame(place);
    };
    place();
    return () => cancelAnimationFrame(frame);
  }, [open]);
  const inside = (node: EventTarget | null) =>
    node instanceof Node &&
    (!!button.current?.parentElement?.contains(node) || !!pop.current?.contains(node));
  const list = (
    <div
      ref={pop}
      className="hx-ds-pop hx-ds-pop--float"
      role="listbox"
      onBlur={(event) => {
        if (!inside(event.relatedTarget)) setOpen(false);
      }}
      onKeyDown={(event) => {
        if (event.key === 'Escape') {
          event.stopPropagation();
          setOpen(false);
          button.current?.focus();
        }
      }}
    >
      {tweak.options.map((o) => (
        <button
          key={String(o.value)}
          type="button"
          role="option"
          className="hx-ds-pop__i"
          aria-selected={o.value === tweak.value}
          onClick={() => {
            setOpen(false);
            if (o.value !== tweak.value) onChange(o.value);
          }}
        >
          <span>{o.text}</span>
          {o.value === tweak.value && <Icon name="check" size="sm" />}
        </button>
      ))}
    </div>
  );
  return (
    <div
      className="hx-ds-dd"
      onBlur={(event) => {
        if (!inside(event.relatedTarget)) setOpen(false);
      }}
      onKeyDown={(event) => {
        if (event.key === 'Escape' && open) {
          event.stopPropagation();
          setOpen(false);
          button.current?.focus();
        }
      }}
    >
      <button
        ref={button}
        type="button"
        className="hx-ds-dd__btn"
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-label={tweak.label}
        onClick={() => setOpen((on) => !on)}
      >
        <span>{tweakValueText(tweak)}</span>
        <Icon name="chevron-down" size="sm" />
      </button>
      {open && (host ? createPortal(list, host) : list)}
    </div>
  );
};

const Step = ({ tweak, onChange }: IControlProps) => (
  <div className="hx-ds-step">
    <button
      type="button"
      aria-label={t('next.ds.prev')}
      onClick={() => onChange(stepOption(tweak, -1).value)}
    >
      <Icon name="chevron-left" size="sm" />
    </button>
    <b>{tweakValueText(tweak)}</b>
    <button type="button" aria-label={t('next.ds.next')} onClick={() => onChange(stepOption(tweak, 1).value)}>
      <Icon name="chevron-right" size="sm" />
    </button>
  </div>
);

/** How long a moved slider stands where the person left it, at most: the board tells its settings every second. */
const HELD_MS = 1200;

const Range = ({ tweak, onChange }: IControlProps) => {
  const ref = useRef<HTMLInputElement>(null);
  const [held, setHeld] = useState<number | null>(null);
  // Let go, the slider keeps the person's value until the board has said its own.
  const timer = useRef(0);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  const min = tweak.min ?? 0;
  const max = tweak.max ?? 0;
  const value = held ?? Number(fitTweak(tweak, tweak.value ?? min) ?? min);
  useLayoutEffect(() => {
    ref.current?.style.setProperty('--p', rangeShare(value, min, max));
  }, [value, min, max]);
  return (
    <div className="hx-ds-range">
      <input
        ref={ref}
        type="range"
        min={min}
        max={max}
        step={rangeStep(tweak)}
        value={value}
        aria-label={tweak.label}
        onChange={(event) => {
          const next = Number(event.currentTarget.value);
          setHeld(next);
          onChange(next);
          window.clearTimeout(timer.current);
          timer.current = window.setTimeout(() => setHeld(null), HELD_MS);
        }}
      />
      <span>{value}</span>
    </div>
  );
};

const Field = ({ tweak, onChange, numeric }: IControlProps & { numeric: boolean }) => {
  const [typed, setTyped] = useState<string | null>(null);
  const shown = typed ?? (tweak.value === null ? '' : String(tweak.value));
  const commit = () => {
    if (typed === null) return;
    if (!numeric) onChange(typed);
    else if (typed.trim() !== '' && Number.isFinite(Number(typed))) {
      const n = Math.min(tweak.max ?? Infinity, Math.max(tweak.min ?? -Infinity, Number(typed)));
      if (n !== tweak.value) onChange(n);
    }
    setTyped(null);
  };
  return (
    <input
      className="hx-ds-field"
      type={numeric ? 'number' : 'text'}
      value={shown}
      aria-label={tweak.label}
      autoComplete="off"
      min={numeric ? (tweak.min ?? undefined) : undefined}
      max={numeric ? (tweak.max ?? undefined) : undefined}
      step={numeric ? (tweak.step ?? 'any') : undefined}
      onChange={(event) => {
        const text = event.currentTarget.value;
        setTyped(text);
        // A number goes on the board as it is typed or stepped by its arrows; one out of its bounds waits for the end.
        const n = Number(text);
        if (numeric && text.trim() !== '' && n >= (tweak.min ?? -Infinity) && n <= (tweak.max ?? Infinity))
          onChange(n);
      }}
      onKeyDown={(event) => {
        if (event.key === 'Enter') commit();
      }}
      onBlur={commit}
    />
  );
};

const Control = ({ tweak, onChange }: IControlProps) => {
  const kind = tweakKind(tweak);
  if (kind === TWEAK_KIND.seg) return <Seg tweak={tweak} onChange={onChange} />;
  if (kind === TWEAK_KIND.colors) return <Dots tweak={tweak} onChange={onChange} />;
  if (kind === TWEAK_KIND.select) return <Dropdown tweak={tweak} onChange={onChange} />;
  if (kind === TWEAK_KIND.step) return <Step tweak={tweak} onChange={onChange} />;
  if (kind === TWEAK_KIND.range) return <Range tweak={tweak} onChange={onChange} />;
  if (kind === TWEAK_KIND.toggle)
    return (
      <button
        type="button"
        className="hx-ds-toggle"
        role="switch"
        aria-checked={tweak.value === true}
        aria-label={tweak.label}
        onClick={() => onChange(tweak.value !== true)}
      >
        <i />
      </button>
    );
  return <Field tweak={tweak} onChange={onChange} numeric={kind === TWEAK_KIND.number} />;
};

export interface ISettingsTabProps {
  /** The settings the board offers now; null while the page has not said them. */
  controls: readonly ITweak[] | null;
  onChange: (name: string, value: TTweakValue) => void;
  /** Puts every setting back as the board is drawn. */
  onReset: () => void;
  /** The page's animations can be slowed: the choice for every board stands first. */
  speed?: boolean;
}

/** The settings of a page that still loads: their rows, shimmering. */
const Loading = () => (
  <div
    className="hx-ds__pane hx-ds__settings hx-ds-wait"
    role="status"
    aria-label={t('next.ds.settings.loading')}
  >
    {[0, 1, 2, 3, 4, 5].map((row) => (
      <div key={row} className="hx-ds-row" aria-hidden="true">
        <Skeleton className="hx-ds-wait__label" />
        <Skeleton className="hx-ds-wait__control" />
      </div>
    ))}
  </div>
);

/** The speed of the animations of every board: the person's own, not a setting of this one. */
const AnimSpeed = () => {
  const value = useAnimSpeed();
  const tweak: ITweak = {
    name: 'anim-speed',
    label: t('next.ds.settings.animSpeed'),
    section: '',
    editor: 'enum',
    value,
    def: 1,
    options: ANIM_SPEEDS.map((speed) => ({
      value: speed,
      text: t('next.ds.settings.animSpeedTimes', {
        speed: speed.toLocaleString(document.documentElement.lang || undefined),
      }),
    })),
    min: null,
    max: null,
    step: null,
  };
  return (
    <div className="hx-ds-row" data-kind={tweakKind(tweak)}>
      <span className="hx-ds-row__label">
        {tweak.label}
        {tweakChanged(tweak) && <b className="hx-ds-changed" aria-label={t('next.ds.settings.changed')} />}
      </span>
      <Control tweak={tweak} onChange={(next) => setAnimSpeed(Number(next))} />
    </div>
  );
};

const SettingsTab = ({ controls, onChange, onReset, speed = false }: ISettingsTabProps) => {
  if (controls === null) return <Loading />;
  if (controls.length === 0 && !speed)
    return <div className="hx-ds__empty">{t('next.ds.settings.none')}</div>;
  const groups = tweakGroups(controls);
  const changed = controls.some(tweakChanged);
  return (
    <div className="hx-ds__pane hx-ds__settings">
      {speed && <AnimSpeed />}
      {groups.map((group) => (
        <Fragment key={group.section}>
          {groups.length > 1 && group.section !== '' && <div className="hx-ds-group">{group.section}</div>}
          {group.items.map((tweak) => (
            <div key={tweak.name} className="hx-ds-row" data-kind={tweakKind(tweak)}>
              <span className="hx-ds-row__label">
                {tweak.label}
                {tweakChanged(tweak) && (
                  <b className="hx-ds-changed" aria-label={t('next.ds.settings.changed')} />
                )}
              </span>
              <Control tweak={tweak} onChange={(value) => onChange(tweak.name, value)} />
            </div>
          ))}
        </Fragment>
      ))}
      {changed && (
        <button type="button" className="hx-ds-reset" onClick={onReset}>
          <Icon name="rotate-ccw" size="sm" />
          {t('next.ds.settings.reset')}
        </button>
      )}
    </div>
  );
};

export default SettingsTab;
