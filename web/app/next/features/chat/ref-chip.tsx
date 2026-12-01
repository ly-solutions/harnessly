// A reference in the agent's text: an icon and a label, a card on hover after 280 ms (the design's .hx-ref), a click
// opens it. What the page knows about it comes from the feed's refs; otherwise only the label shows.
//
// A merge request, a pull request or a commit is a chip only from its link (markdown.tsx): the page never guesses the
// project of a bare `!80`, so no chip opens the wrong place or nothing.
//
// A link (and a merge request's) is an <a>: a plain click opens our site in the pane and any other in a new tab of the
// browser (features/chat/pane-sites.ts); ⌘/Ctrl-click, the middle button and the menu's «Открыть в браузере» always
// open it outside; a right click or a held finger opens its menu.
import { createContext, useContext, type MouseEvent } from 'react';
import { useLinkMenu } from '@/next/features/chat/link-menu';
import { LINK_PLACE, linkPlace, openOutside, opensOutside } from '@/next/features/chat/pane-sites';
import { bareRef } from '@/next/features/chat/refs';
import { deviceSiteOf } from '@/next/features/pane/device-site';
import { appConfig } from '@/platform/config';
import { usePaneSites } from '@/next/stores/pane-sites';
import { useConversation, useConvsAnswered } from '@/next/stores/conversations';
import type { ConvId } from '@/next/protocol/v2';
import type { RefInfo, RefKind } from '@/next/features/chat/types';
import Icon, { type TIconName } from '@/next/ui/icon';
import { t } from '@/next/i18n';

export interface IRefContext {
  refs: Readonly<Record<string, RefInfo>>;
  onOpen: ((kind: RefKind, label: string, href: string | null) => void) | null;
  /** The Markdown files the conversation touched: a path to one in inline code is a chip. */
  docs?: ReadonlySet<string>;
}

export const RefContext = createContext<IRefContext>({ refs: {}, onOpen: null });

const ICONS: Record<RefKind, TIconName> = {
  task: 'list-checks',
  mr: 'git-pull-request',
  file: 'file-code',
  link: 'link',
  chat: 'message-square',
};

const KIND_KEYS: Record<RefKind, string> = {
  task: 'next.ref.task',
  mr: 'next.ref.mr',
  file: 'next.ref.file',
  link: 'next.ref.link',
  chat: 'next.ref.chat',
};

interface IRefChipProps {
  kind: RefKind;
  label: string;
  href?: string | null;
  /** What the chip says when it is not the label itself (a link's text). */
  text?: string;
  /** The whole of what the chip shortens (a file's path), shown on hover. */
  hint?: string;
}

interface IChipBodyProps {
  kind: RefKind;
  label: string;
  text?: string;
}

const ChipBody = ({ kind, label, text }: IChipBodyProps) => {
  const { refs } = useContext(RefContext);
  const info = refs[label] ?? bareRef(kind, label);
  return (
    <>
      <Icon name={ICONS[kind]} size="sm" />
      <span className="hx-ref__label">{text ?? info.label}</span>
      {info.title && (
        <span className="hx-ref__card" role="tooltip">
          <span className="hx-ref__kind">
            <Icon name={ICONS[kind]} size="sm" />
            {t(KIND_KEYS[kind])}
          </span>
          <span className="hx-ref__title">{info.title}</span>
          {(info.status || info.meta) && (
            <span className="hx-ref__row">
              {info.status && (
                <span className="hx-ref__status" data-tone={info.tone ?? undefined}>
                  {info.status}
                </span>
              )}
              {info.meta && <span className="hx-ref__meta">{info.meta}</span>}
            </span>
          )}
          <span className="hx-ref__go">{t('next.ref.open')}</span>
        </span>
      )}
    </>
  );
};

/** A click the browser itself opens in a new tab: ⌘/Ctrl, Shift or the middle button. */
export const isOutsideClick = (
  event: Pick<MouseEvent, 'metaKey' | 'ctrlKey' | 'shiftKey' | 'button'>,
): boolean => event.metaKey || event.ctrlKey || event.shiftKey || event.button === 1;

interface ILinkChipProps extends IChipBodyProps {
  href: string;
}

// A plain click can open the device viewer. Modifier clicks and the original-link menu still use the browser.
const LinkChip = ({ kind, label, href, text }: ILinkChipProps) => {
  const { onOpen } = useContext(RefContext);
  const sites = usePaneSites();
  const onPane = onOpen && (() => onOpen(kind, label, href));
  const { handlers, held, menu } = useLinkMenu({ href, onPane, outside: true });
  // A merge request opens with its diff in the pane wherever its GitLab is.
  const inPane =
    onPane !== null &&
    (kind === 'mr' ||
      linkPlace(href, sites) === LINK_PLACE.pane ||
      (appConfig().features['unified-connections'] === true && deviceSiteOf(href) !== null));
  const click = (event: MouseEvent<HTMLAnchorElement>) => {
    if (isOutsideClick(event)) return;
    event.preventDefault();
    if (held()) return;
    if (inPane) onPane();
    else openOutside(href);
  };
  return (
    <>
      <a
        className="hx-ref"
        data-type={kind}
        data-place={inPane ? LINK_PLACE.pane : LINK_PLACE.outside}
        href={href}
        target="_blank"
        rel="noopener noreferrer"
        onClick={click}
        {...handlers}
      >
        <ChipBody kind={kind} label={label} text={text} />
      </a>
      {menu}
    </>
  );
};

/**
 * A chat the agent's text names: its icon and its title; a click opens it, as its row in the sidebar does.
 * A chat that is gone is a quiet chip saying so; a bare id of no chat known stays text.
 */
const ChatChip = ({ id, text, linked }: { id: string; text?: string; linked: boolean }) => {
  const { onOpen } = useContext(RefContext);
  const conv = useConversation(id as ConvId);
  const answered = useConvsAnswered(null);
  const gone = !conv && answered;
  const words = conv?.title || text || id;
  if (gone && !linked) return <>{text ?? id}</>;
  if (gone)
    return (
      <span
        className="hx-ref"
        data-type="chat"
        data-gone="true"
        title={t('next.ref.chatGone')}
        aria-disabled="true"
      >
        <Icon name={ICONS.chat} size="sm" />
        <span className="hx-ref__label">{text || id}</span>
      </span>
    );
  const open = () => onOpen?.('chat', id, null);
  return (
    <span
      className="hx-ref"
      data-type="chat"
      title={t('next.ref.chatOpen')}
      role="button"
      tabIndex={0}
      onClick={open}
      onKeyDown={(event) => {
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault();
          open();
        }
      }}
    >
      <Icon name={ICONS.chat} size="sm" />
      <span className="hx-ref__label">{words}</span>
    </span>
  );
};

const RefChip = ({ kind, label, href = null, text, hint }: IRefChipProps) => {
  const { onOpen } = useContext(RefContext);
  if (kind === 'chat') return <ChatChip id={label} text={text} linked={href !== null} />;
  if ((kind === 'link' || kind === 'mr') && opensOutside(href))
    return <LinkChip kind={kind} label={label} href={href} text={text} />;
  const open = () => onOpen?.(kind, label, href);
  return (
    <span
      className="hx-ref"
      data-type={kind}
      title={hint}
      role="button"
      tabIndex={0}
      onClick={open}
      onKeyDown={(event) => {
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault();
          open();
        }
      }}
    >
      <ChipBody kind={kind} label={label} text={text} />
    </span>
  );
};

export default RefChip;
