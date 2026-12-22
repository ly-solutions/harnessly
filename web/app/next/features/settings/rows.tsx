// The parts the Settings pages are made of, after the design's .hx-set: a group with a title and a card of rows, a row
// with its label, hint and control (a switch, side-by-side choices, a menu, a link), and the buttons. A row that waits
// for the machine turns a ring and keeps the old value until the answer comes.
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import type { IChoice } from '@/next/features/settings/options';
import { SettingPlace } from '@/next/features/settings/setting-place';
import { t } from '@/next/i18n';
import Icon from '@/next/ui/icon';
import { usePresentFlag } from '@/next/ui/presence';
import Switch from '@/next/ui/switch';
import Tooltip from '@/next/ui/tooltip';
import { usePhone } from '@/next/ui/use-media';

/** A menu's exit, as long as hx-set-menu-out in settings.css. */
const MENU_EXIT_MS = 150;

interface IGroupProps {
  title?: string;
  foot?: ReactNode;
  /** The card's own class (rules, environment). */
  card?: string;
  children: ReactNode;
}

/** A titled card of rows with an optional note under it. */
export const Group = ({ title, foot, card, children }: IGroupProps) => (
  <div className="hx-set__group">
    {title && <div className="hx-set__group-title">{title}</div>}
    <div className={card ? `hx-set__card ${card}` : 'hx-set__card'}>{children}</div>
    {foot && <div className="hx-set__foot">{foot}</div>}
  </div>
);

export const Spin = () => (
  <span className="hx-set__spin" aria-hidden="true">
    <Icon name="loader-circle" size="sm" />
  </span>
);

interface IRowProps {
  type: 'switch' | 'seg' | 'menu' | 'link';
  label: string;
  hint?: string | null;
  /** Optional leading icon box (.hx-set__pm2-lg). */
  icon?: string;
  /** Optional compact «?» info tooltip shown beside the label (board #139). */
  tip?: string | null;
  busy?: boolean;
  /** The setting cannot be changed from here: the row is shown dimmed, its hint says why. */
  off?: boolean;
  /** An agent has just changed the setting: the row is lit and says what it was (a ChangedMark). */
  mark?: ReactNode;
  /** The setting's key in the machine's catalog: the row says for which machines its value holds. */
  setting?: string;
  children: ReactNode;
}

export const Row = ({
  type,
  label,
  hint,
  icon,
  tip,
  busy = false,
  off = false,
  mark,
  setting,
  children,
}: IRowProps) => (
  <div
    className="hx-set__row"
    data-type={type}
    data-busy={busy || undefined}
    data-off={off || undefined}
    data-changed={mark ? true : undefined}
    aria-busy={busy || undefined}
  >
    {icon && (
      <span className="hx-set__pm2-lg" aria-hidden="true">
        <Icon name={icon} size="sm" />
      </span>
    )}
    <div className="hx-set__row-text">
      <span className="hx-set__row-label">
        {label}
        {tip && (
          <Tooltip label={tip} tappable>
            <button type="button" className="hx-set__qtip" aria-label={tip}>
              ?
            </button>
          </Tooltip>
        )}
      </span>
      {hint && <span className="hx-set__row-hint">{hint}</span>}
      {mark}
      {setting && <SettingPlace setting={setting} />}
    </div>
    <Spin />
    {children}
  </div>
);

interface IChoiceProps<V extends string | number | null> {
  placeholder?: string;
  label: string;
  value: V;
  /** `icon`: a glyph before the label (side-by-side choices only). */
  choices: readonly {
    value: V;
    label: string;
    sub?: string | null;
    icon?: string;
    art?: ReactNode;
    disabled?: boolean;
  }[];
  onPick: (value: V) => void;
  disabled?: boolean;
}

export const SegControl = <V extends string | number>({
  label,
  value,
  choices,
  onPick,
  disabled = false,
}: IChoiceProps<V>) => (
  <div className="hx-set__seg" role="radiogroup" aria-label={label} aria-disabled={disabled || undefined}>
    {choices.map((choice) => (
      <button
        key={choice.value}
        type="button"
        className="hx-set__seg-item"
        role="radio"
        aria-checked={choice.value === value}
        disabled={disabled}
        onClick={() => choice.value !== value && onPick(choice.value)}
      >
        {choice.art}
        {choice.icon && <Icon name={choice.icon} size="sm" />}
        {choice.label}
      </button>
    ))}
  </div>
);

/** Room the menu keeps from what lies over the page's foot (the Settings field), px. */
const MENU_GAP = 8;
/** The air kept between a menu and the edge of the window. */
const MENU_EDGE = 8;

/**
 * True when the menu under its button would go under what lies over the page's foot (the agent's field of Settings,
 * --hx-isle-h) or past the window's edge, and there is more room above («Как сейчас» opened and nothing
 * showed).
 */
export const opensUp = (
  button: DOMRect,
  menuHeight: number,
  viewport: number,
  foot: number,
  top = 0,
): boolean => {
  const below = viewport - foot - button.bottom - MENU_GAP;
  return below < menuHeight && button.top - top - MENU_GAP > below;
};

/** One of a list, opened under its button, or over it when there is no room under it; on a phone a sheet from the
 *  bottom edge over everything (the field of Settings too), so it is never hidden behind it. */
export const MenuControl = ({
  placeholder,
  label,
  value,
  choices,
  onPick,
  disabled = false,
}: IChoiceProps<string | number | null>) => {
  const [open, setOpen] = useState(false);
  const menu = usePresentFlag(open, MENU_EXIT_MS);
  const root = useRef<HTMLDivElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const phone = usePhone();
  const [up, setUp] = useState(false);
  // The room on the side the menu opens to: longer than it, the list scrolls inside (the menu never leaves the screen).
  const [room, setRoom] = useState<number | null>(null);
  const current = choices.find((choice) => choice.value === value);

  // Before the frame is painted: the menu stands where it fits.
  useLayoutEffect(() => {
    const button = root.current;
    const menuEl = list.current;
    if (!open || phone || !button || !menuEl) return;
    const foot = Number.parseFloat(getComputedStyle(button).getPropertyValue('--hx-isle-h') || '0');
    const rect = button.getBoundingClientRect();
    // The Settings tab is clipped by the main window, below the strip and above its bottom margin.
    const page = button.closest('.hx-set__page')?.getBoundingClientRect();
    const top = page?.top ?? 0;
    const bottom = page?.bottom ?? window.innerHeight;
    const upward = opensUp(rect, menuEl.scrollHeight, bottom, foot, top);
    const below = bottom - foot - rect.bottom - MENU_GAP - MENU_EDGE;
    const above = rect.top - top - MENU_GAP - MENU_EDGE;
    setUp(upward);
    setRoom(Math.max(120, upward ? above : below));
  }, [open, phone]);

  useEffect(() => {
    if (!open) return;
    const away = (event: PointerEvent) => {
      const target = event.target as Node;
      if (!root.current?.contains(target) && !list.current?.contains(target)) setOpen(false);
    };
    const escape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setOpen(false);
    };
    document.addEventListener('pointerdown', away);
    document.addEventListener('keydown', escape);
    return () => {
      document.removeEventListener('pointerdown', away);
      document.removeEventListener('keydown', escape);
    };
  }, [open]);

  return (
    <div className="hx-set__pick" ref={root}>
      <button
        type="button"
        className="hx-set__pick-btn"
        aria-haspopup="listbox"
        aria-expanded={open}
        disabled={disabled}
        onClick={() => setOpen((now) => !now)}
      >
        <span>{current?.label ?? placeholder ?? t('next.settings.unchosen')}</span>
        <Icon name="chevron-down" size="sm" />
      </button>
      {menu.mounted &&
        portal(
          phone,
          <div
            ref={list}
            className="hx-set-menu"
            data-state={menu.state}
            data-up={(!phone && up) || undefined}
            data-sheet={phone || undefined}
            style={!phone && room !== null ? { maxHeight: room } : undefined}
            role="listbox"
            aria-label={label}
          >
            {choices.map((choice) => (
              <button
                key={String(choice.value)}
                type="button"
                className="hx-set-menu__item"
                role="option"
                aria-selected={choice.value === value}
                disabled={choice.disabled}
                onClick={() => {
                  setOpen(false);
                  if (choice.value !== value) onPick(choice.value);
                }}
              >
                <span className="hx-set-menu__text">
                  <span>{choice.label}</span>
                  {choice.sub && <span className="hx-set-menu__sub">{choice.sub}</span>}
                </span>
                <Icon name="check" size="sm" />
              </button>
            ))}
          </div>,
        )}
    </div>
  );
};

/** On a phone the sheet goes to the page's body, over every layer of the screen; elsewhere it stays by its button. */
const portal = (phone: boolean, node: ReactNode): ReactNode =>
  phone && typeof document !== 'undefined' ? createPortal(node, document.body) : node;

interface ISwitchRowProps {
  label: string;
  hint?: string | null;
  icon?: string;
  tip?: string | null;
  on: boolean;
  busy?: boolean;
  mark?: ReactNode;
  setting?: string;
  onChange: (on: boolean) => void;
}

export const SwitchRow = ({ label, hint, icon, tip, on, busy, mark, setting, onChange }: ISwitchRowProps) => (
  <Row
    type="switch"
    label={label}
    hint={hint}
    icon={icon}
    tip={tip}
    busy={busy}
    mark={mark}
    setting={setting}
  >
    <Switch label={label} checked={on} onChange={onChange} />
  </Row>
);

interface ISegRowProps<V extends string | number> {
  label: string;
  hint?: string | null;
  icon?: string;
  tip?: string | null;
  value: V | null;
  choices: readonly { value: V; label: string; icon?: string; art?: ReactNode }[];
  busy?: boolean;
  off?: boolean;
  mark?: ReactNode;
  setting?: string;
  onPick: (value: V) => void;
}

export const SegRow = <V extends string | number>({
  label,
  hint,
  icon,
  tip,
  value,
  choices,
  busy,
  off,
  mark,
  setting,
  onPick,
}: ISegRowProps<V>) => (
  <Row
    type="seg"
    label={label}
    hint={hint}
    icon={icon}
    tip={tip}
    busy={busy}
    off={off}
    mark={mark}
    setting={setting}
  >
    <SegControl label={label} value={value as V} choices={choices} onPick={onPick} disabled={off} />
  </Row>
);

interface IMenuRowProps {
  placeholder?: string;
  label: string;
  hint?: string | null;
  icon?: string;
  tip?: string | null;
  value: string | number | null;
  choices: readonly IChoice[];
  busy?: boolean;
  off?: boolean;
  mark?: ReactNode;
  setting?: string;
  onPick: (value: string | number | null) => void;
}

export const MenuRow = ({
  placeholder,
  label,
  hint,
  icon,
  tip,
  value,
  choices,
  busy,
  off,
  mark,
  setting,
  onPick,
}: IMenuRowProps) => (
  <Row
    type="menu"
    label={label}
    hint={hint}
    icon={icon}
    tip={tip}
    busy={busy}
    off={off}
    mark={mark}
    setting={setting}
  >
    <MenuControl
      placeholder={placeholder}
      label={label}
      value={value}
      choices={choices}
      onPick={onPick}
      disabled={off || busy}
    />
  </Row>
);

interface ILinkRowProps {
  label: string;
  hint?: string | null;
  action: string;
  onAction: () => void;
}

export const LinkRow = ({ label, hint, action, onAction }: ILinkRowProps) => (
  <Row type="link" label={label} hint={hint}>
    <button type="button" className="hx-set__link" onClick={onAction}>
      {action}
      <Icon name="chevron-right" size="sm" />
    </button>
  </Row>
);

interface IButtonProps {
  tone: 'primary' | 'ghost' | 'danger';
  busy?: boolean;
  disabled?: boolean;
  icon?: string;
  /** What an action found, said on the button that did it (its icon takes the colour). */
  result?: 'ok' | 'failed';
  onClick: () => void;
  children: ReactNode;
}

/** The design's .hx-set__btn: a pill whose label stays while a ring turns beside it. */
export const SetButton = ({
  tone,
  busy = false,
  disabled = false,
  icon,
  result,
  onClick,
  children,
}: IButtonProps) => (
  <button
    type="button"
    className="hx-set__btn"
    data-tone={tone}
    data-result={result}
    data-busy={busy || undefined}
    aria-busy={busy || undefined}
    disabled={disabled}
    onClick={onClick}
  >
    {icon && <Icon name={icon} size="sm" />}
    <span className="hx-set__btn-label">{children}</span>
    <Icon name="loader-circle" size="sm" className="hx-set__btn-spin" />
  </button>
);

/** A sentence in place of a card: why the section has nothing to show or cannot change something. */
export const Note = ({ children }: { children: ReactNode }) => (
  <div className="hx-set__note" role="status">
    {children}
  </div>
);

/** A form error line, as the design's key form. */
export const FormError = ({ className, children }: { className?: string; children: ReactNode }) => (
  <div className={className ? `hx-key-form__err ${className}` : 'hx-key-form__err'} role="alert">
    <Icon name="triangle-alert" size="sm" />
    {children}
  </div>
);
