// Shared Sinopia Studio top bar wrapper: one `.hx-browser__bar` chrome across mockups,
// presentations (decks), 3D scenes, and video — compact mode switch on the left, address/title pill in the middle,
// and mode-specific actions on the right.
import { useContext, type ReactNode, type RefObject } from 'react';
import Icon from '@/next/ui/icon';
import ModeButton from '@/next/features/designly/mode-button';
import { PhoneChatContext } from '@/next/features/designly/phone-chat';
import { t } from '@/next/i18n';
import type { ISiteMode } from '@/next/features/designly/site-view';

export interface IStudioAddress {
  title: string;
  subtitle?: string;
  className?: string;
  titleClassName?: string;
  /** Tooltip on the address pill; defaults to title. */
  hint?: string;
  /** Optional click handler to make the pill interactive. */
  onClick?: () => void;
  chevron?: boolean;
  expanded?: boolean;
}

export interface IStudioBarProps {
  className?: string;
  barRef?: RefObject<HTMLElement | null>;
  compact?: boolean;
  /** View/edit mode switch, always rendered as the compact icon pill on the left. */
  mode?: ISiteMode;
  /** Controls before the mode switch (back button, panel toggle, narrow-screen chat button). */
  beforeMode?: ReactNode;
  /** Controls right after the mode switch (reload button, etc.). */
  afterMode?: ReactNode;
  /** Center address pill: either a structured title/subtitle or custom `.hx-browser__addr` content. */
  address?: IStudioAddress | ReactNode;
  /** Mode-specific actions on the right of the address pill. */
  right?: ReactNode;
}

const isStudioAddress = (v: IStudioAddress | ReactNode): v is IStudioAddress =>
  typeof v === 'object' && v !== null && 'title' in v && !('$$typeof' in v);

export const StudioAddress = ({
  title,
  subtitle,
  className,
  titleClassName,
  hint,
  onClick,
  chevron,
  expanded,
}: IStudioAddress) => {
  const inner = (
    <>
      <span className={titleClassName ? `hx-browser__page-name ${titleClassName}` : 'hx-browser__page-name'}>
        {title}
      </span>
      {subtitle && subtitle !== title && <span className="hx-browser__path">{subtitle}</span>}
      {chevron && <Icon name="chevrons-up-down" size="sm" className="hx-browser__chev" />}
    </>
  );
  return (
    <div className={className ? `hx-browser__addr ${className}` : 'hx-browser__addr'}>
      {onClick ? (
        <button
          type="button"
          className="hx-browser__url"
          title={hint ?? title}
          aria-expanded={expanded}
          onClick={onClick}
        >
          {inner}
        </button>
      ) : (
        <div className="hx-browser__url hx-studio-bar__url" title={hint ?? title} aria-disabled="true">
          {inner}
        </div>
      )}
    </div>
  );
};

/** «Чат» of a phone: the design's chat in a sheet over it (phone-chat.tsx). */
const PhoneChatButton = () => {
  const chat = useContext(PhoneChatContext);
  if (!chat) return null;
  return (
    <button
      type="button"
      className="hx-head-btn"
      data-k="phone-chat"
      aria-label={t('next.pane.chat')}
      aria-expanded={chat.open}
      onClick={chat.onOpen}
    >
      <Icon name="message-square" />
    </button>
  );
};

const StudioBar = ({
  className,
  barRef,
  compact,
  mode,
  beforeMode,
  afterMode,
  address,
  right,
}: IStudioBarProps) => (
  <header
    ref={barRef}
    className={className ? `hx-browser__bar hx-studio-bar ${className}` : 'hx-browser__bar hx-studio-bar'}
    data-compact={compact}
  >
    {beforeMode}
    {mode && !compact && <ModeButton mode={{ ...mode, versions: undefined }} icons />}
    {afterMode}
    {isStudioAddress(address) ? <StudioAddress {...address} /> : address}
    <PhoneChatButton />
    {right}
  </header>
);

export default StudioBar;
