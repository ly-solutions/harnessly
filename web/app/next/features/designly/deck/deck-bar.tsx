// The deck's top bar: shared StudioBar chrome matching mockups 1-to-1, with interactive slide picker in the
// address pill, locked Video tab tooltip when no recording exists, and new Metis Tooltip hints throughout.
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { t } from '@/next/i18n';
import Icon from '@/next/ui/icon';
import Tooltip from '@/next/ui/tooltip';
import { SIDE } from '@/next/ui/hover-intent';
import StudioBar, { StudioAddress } from '@/next/features/designly/studio-bar';
import type { ISiteMode } from '@/next/features/designly/site-view';
import type { IDeckBoard } from '@/next/features/designly/deck/deck-view';
import {
  DECK_OPENS,
  DECK_SCREEN,
  type TDeckOpens,
  type TDeckScreen,
} from '@/next/features/designly/deck/types';
import { ProjectDownloadMenu, type IDownloadItem } from '@/next/features/designly/project-downloads';

export interface IDeckBarProps {
  /** The switch between looking and editing; absent in the pane of a chat. */
  mode?: ISiteMode;
  screen: TDeckScreen;
  title: string;
  /** The screen's place: the slide's title, «Запись», «3 из 5». */
  crumb: string;
  /** All slides for the address pill switcher dropdown. */
  boards?: readonly IDeckBoard[];
  /** Current 0-based slide index. */
  index?: number;
  onGo?: (index: number) => void;
  onAddSlide?: () => void;
  onBack?: () => void;
  /** Edit: the left panel's switch (kept for DeckMenu/phone; no longer shown as a bar button). */
  onPanel: () => void;
  panelOn: boolean;
  onComment: () => void;
  /** The pins of the slide's comments, shown or hidden; absent or none open: no button. */
  pins?: { count: number; shown: boolean; toggle: () => void };
  onStyle: () => void;
  styleOn: boolean;
  onShow: () => void;
  onRec: () => void;
  /** Why «Показать» and «Записать» cannot start now (no slides yet, the agent is making them); null when they can. */
  playBlocked: string | null;
  /** Whether a finished video recording exists; when false, the «Видео» segment is locked with a tooltip. */
  hasVideo?: boolean;
  /** Absent: the person may not share this deck. */
  onShare?: () => void;
  /** The kit's chip, before the share button. */
  kit?: ReactNode;
  shareOn: boolean;
  onMore: () => void;
  moreOn: boolean;
  /** Link: slides or video, and the full screen. */
  lmode: TDeckOpens;
  onLmode: (mode: TDeckOpens) => void;
  onFull: () => void;
  /** Montage: the video's link and its MP4. */
  onVideoLink: () => void;
  onDownloadMp4: () => void;
  /** «Скачать»: the deck's formats (deck-menu's deckDownloads); «Ещё» opens it too, so it is held from outside. */
  downloads: readonly IDownloadItem[];
  downloadOn: boolean;
  onDownloadOn: (open: boolean) => void;
}

interface IBarButtonProps {
  k: string;
  icon?: string;
  label: string;
  kbd?: string;
  /** The red dot of «Записать» instead of an icon. */
  dot?: boolean;
  pressed?: boolean;
  disabled?: boolean;
  className?: string;
  /** Unavailable for this reason: the button stays hoverable (aria-disabled) so the reason shows as its hint. */
  blocked?: string | null;
  onClick?: () => void;
}

const BarButton = ({
  k,
  icon,
  label,
  kbd,
  dot,
  pressed,
  disabled,
  className,
  blocked = null,
  onClick,
}: IBarButtonProps) => (
  <Tooltip
    label={blocked ?? label}
    keys={blocked === null && kbd ? [kbd] : undefined}
    side={SIDE.bottom}
    disabled={disabled && blocked === null}
  >
    <button
      type="button"
      className={className ? `hx-head-btn ${className}` : 'hx-head-btn'}
      data-k={k}
      aria-label={label}
      aria-pressed={pressed}
      aria-disabled={blocked !== null ? true : undefined}
      disabled={disabled}
      onClick={blocked !== null ? undefined : onClick}
    >
      {dot && <span className="hx-deck-dot" />}
      {icon && <Icon name={icon} />}
    </button>
  </Tooltip>
);

/** Slide switcher dropdown anchored to the StudioAddress pill, matching SiteView's `.hx-pgpick` 1-to-1. */
const SlideAddressPicker = ({
  title,
  crumb,
  boards,
  index,
  onGo,
  onAddSlide,
}: {
  title: string;
  crumb: string;
  boards?: readonly IDeckBoard[];
  index?: number;
  onGo?: (index: number) => void;
  onAddSlide?: () => void;
}) => {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const canPick = Boolean(boards && boards.length > 0 && onGo);

  useEffect(() => {
    if (!open) return;
    const onDown = (event: PointerEvent) => {
      if (rootRef.current && !rootRef.current.contains(event.target as Node)) setOpen(false);
    };
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setOpen(false);
    };
    window.addEventListener('pointerdown', onDown, true);
    window.addEventListener('keydown', onKey);
    return () => {
      window.removeEventListener('pointerdown', onDown, true);
      window.removeEventListener('keydown', onKey);
    };
  }, [open]);

  if (!canPick) {
    return (
      <StudioAddress
        className="hx-deck__addr"
        title={crumb || title}
        titleClassName={crumb ? 'hx-deck__crumb' : undefined}
        subtitle={crumb ? title : undefined}
      />
    );
  }

  return (
    <div ref={rootRef} className="hx-browser__addr hx-deck__addr">
      <button
        type="button"
        className="hx-browser__url"
        title={crumb ? `${crumb} · ${title}` : title}
        aria-haspopup="listbox"
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
      >
        <span className={crumb ? 'hx-browser__page-name hx-deck__crumb' : 'hx-browser__page-name'}>
          {crumb || title}
        </span>
        {crumb && title !== crumb && <span className="hx-browser__path">{title}</span>}
        <Icon name="chevrons-up-down" size="sm" className="hx-browser__chev" />
      </button>
      {open && (
        <div className="hx-pgpick hx-deck__pgpick" data-boards="" role="listbox" aria-label={title}>
          <div className="hx-pgpick__list">
            {boards!.map((board, i) => {
              const active = i === index;
              const cleanTitle = board.title.replace(/^\s*0?\d+\s*[·.–—-]\s*/, '').trim() || board.title;
              return (
                <button
                  key={board.path}
                  type="button"
                  role="option"
                  aria-selected={active}
                  className="hx-option"
                  onClick={() => {
                    onGo!(i);
                    setOpen(false);
                  }}
                >
                  <span className="hx-deck__pgnum">{String(i + 1).padStart(2, '0')}</span>
                  <span className="hx-option__name">{cleanTitle}</span>
                  {active && <Icon name="check" size="sm" className="hx-option__check" />}
                </button>
              );
            })}
          </div>
          {onAddSlide && (
            <button
              type="button"
              className="hx-pgpick__new"
              onClick={() => {
                setOpen(false);
                onAddSlide();
              }}
            >
              <Icon name="plus" size="sm" />
              <span>{t('next.deck.strip.add')}</span>
            </button>
          )}
        </div>
      )}
    </div>
  );
};

const DeckBar = (p: IDeckBarProps) => {
  const edit = p.screen === DECK_SCREEN.edit;
  const link = p.screen === DECK_SCREEN.link;
  const cut = p.screen === DECK_SCREEN.cut;
  const videoLocked = p.hasVideo === false;

  const download = (
    <ProjectDownloadMenu
      items={p.downloads}
      open={p.downloadOn}
      onOpenChange={p.onDownloadOn}
      trigger={
        <Tooltip label={t('next.download.label')} side={SIDE.bottom}>
          <button
            type="button"
            className="hx-head-btn"
            data-k="download"
            aria-label={t('next.download.label')}
          >
            <Icon name="download" />
          </button>
        </Tooltip>
      }
    />
  );

  return (
    <StudioBar
      className="hx-deck__bar"
      mode={p.mode && (edit || link) ? p.mode : undefined}
      beforeMode={
        p.onBack ? (
          <BarButton k="back" icon="arrow-left" label={t('next.deck.bar.back')} onClick={p.onBack} />
        ) : undefined
      }
      address={
        <SlideAddressPicker
          title={p.title}
          crumb={p.crumb}
          boards={edit || link ? p.boards : undefined}
          index={p.index}
          onGo={p.onGo}
          onAddSlide={edit ? p.onAddSlide : undefined}
        />
      }
      right={
        <>
          {(edit || link) && p.kit}
          {edit && (
            <>
              {p.pins && p.pins.count > 0 && (
                <Tooltip
                  label={t(p.pins.shown ? 'next.site.commentsHide' : 'next.site.commentsShow')}
                  side={SIDE.bottom}
                >
                  <button
                    type="button"
                    className="hx-head-btn hx-deck__pins"
                    data-k="pins"
                    aria-pressed={p.pins.shown}
                    aria-label={t(p.pins.shown ? 'next.site.commentsHide' : 'next.site.commentsShow')}
                    onClick={p.pins.toggle}
                  >
                    <Icon name={p.pins.shown ? 'message-square-text' : 'message-square'} />
                    <span className="hx-browser__count">{p.pins.count}</span>
                  </button>
                </Tooltip>
              )}
              <BarButton
                k="show"
                icon="play"
                label={t('next.deck.bar.show')}
                kbd="P"
                blocked={p.playBlocked}
                onClick={p.onShow}
              />
              <BarButton
                k="rec"
                label={t('next.deck.bar.record')}
                kbd="R"
                dot
                blocked={p.playBlocked}
                onClick={p.onRec}
              />
              <BarButton
                k="share"
                icon="share"
                className="hx-browser__share"
                label={t('next.deck.bar.share')}
                pressed={p.shareOn}
                disabled={!p.onShare}
                onClick={p.onShare}
              />
              {/* Hidden trigger host so «Скачать…» from DeckMenu still opens ProjectDownloadMenu in edit mode. */}
              <span className="hx-deck__dl-anchor" aria-hidden="true">
                <ProjectDownloadMenu
                  items={p.downloads}
                  open={p.downloadOn}
                  onOpenChange={p.onDownloadOn}
                  trigger={<span />}
                />
              </span>
            </>
          )}
          {link && (
            <>
              <div className="hx-deck-seg hx-deck__lmode" role="group">
                <button
                  type="button"
                  data-on={p.lmode !== DECK_OPENS.video ? '1' : '0'}
                  aria-pressed={p.lmode !== DECK_OPENS.video}
                  onClick={() => p.onLmode(DECK_OPENS.slides)}
                >
                  {t('next.deck.bar.slides')}
                </button>
                {videoLocked ? (
                  <Tooltip label={t('next.deck.bar.videoLocked')} side={SIDE.bottom}>
                    <button
                      type="button"
                      className="hx-deck-seg__locked"
                      data-on="0"
                      aria-disabled="true"
                      onClick={(e) => e.preventDefault()}
                    >
                      <Icon name="lock" size="sm" />
                      <span>{t('next.deck.bar.video')}</span>
                    </button>
                  </Tooltip>
                ) : (
                  <button
                    type="button"
                    data-on={p.lmode === DECK_OPENS.video ? '1' : '0'}
                    aria-pressed={p.lmode === DECK_OPENS.video}
                    onClick={() => p.onLmode(DECK_OPENS.video)}
                  >
                    {t('next.deck.bar.video')}
                  </button>
                )}
              </div>
              {p.pins && p.pins.count > 0 && (
                <Tooltip
                  label={t(p.pins.shown ? 'next.site.commentsHide' : 'next.site.commentsShow')}
                  side={SIDE.bottom}
                >
                  <button
                    type="button"
                    className="hx-head-btn hx-deck__pins"
                    data-k="pins"
                    aria-pressed={p.pins.shown}
                    aria-label={t(p.pins.shown ? 'next.site.commentsHide' : 'next.site.commentsShow')}
                    onClick={p.pins.toggle}
                  >
                    <Icon name={p.pins.shown ? 'message-square-text' : 'message-square'} />
                    <span className="hx-browser__count">{p.pins.count}</span>
                  </button>
                </Tooltip>
              )}
              <BarButton
                k="comment"
                icon="message-square-plus"
                label={t('next.deck.bar.comment')}
                kbd="C"
                onClick={p.onComment}
              />
              {download}
              <BarButton
                k="share"
                icon="share"
                className="hx-browser__share"
                label={t('next.deck.bar.share')}
                pressed={p.shareOn}
                disabled={!p.onShare}
                onClick={p.onShare}
              />
              <BarButton
                k="full"
                icon="maximize-2"
                label={t('next.deck.bar.full')}
                kbd="F"
                onClick={p.onFull}
              />
            </>
          )}
          {cut && (
            <>
              <BarButton k="vlink" icon="share" label={t('next.deck.bar.link')} onClick={p.onVideoLink} />
              <BarButton
                k="mp4"
                icon="download"
                label={t('next.deck.bar.downloadMp4')}
                onClick={p.onDownloadMp4}
              />
            </>
          )}
          <BarButton
            k="more"
            icon="ellipsis"
            label={t('next.deck.bar.more')}
            pressed={p.moreOn}
            onClick={p.onMore}
          />
        </>
      }
    />
  );
};

export default DeckBar;
