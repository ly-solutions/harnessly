// «Скачать» of a Sinopia project: one menu wherever a design, a deck or a video shows — the bar's own button,
// «Ещё», a page's row in the list of pages and its tab — in the right pane, the full view and the editing one; on a
// phone it is a bottom sheet (MenuPanel). Each download is a job of the machine (deck/exports.ts) that ends in the
// browser's download. The whole project as a ZIP is for those who may change it.
import { createKeyedStore, useKey } from '@/next/core/store';
import Spinner from '@/next/ui/spinner';
import { offlineDownload } from './offline-download';
import { Menu } from '@base-ui/react/menu';
import { Fragment, type ReactElement } from 'react';
import Icon from '@/next/ui/icon';
import { t } from '@/next/i18n';
import MenuPanel, { MenuRoot, useMenuActions } from '@/next/ui/menu-panel';
import type { MachineId } from '@/next/protocol/v2';
import { downloadPdf } from '@/next/features/designly/deck/download-pdf';
import { runDeckExport } from '@/next/features/designly/deck/exports';
import type { IPageView } from '@/next/features/designly/page-view';
import { DECK_EXPORT, type TDeckExport } from '@/next/features/designly/deck/types';

export interface IProjectDownloadsOf {
  machine: MachineId;
  artifact: string;
  title?: string;
  /** The page on screen (its board's path or id); null where there is none. */
  board: string | null;
  /** A page as it stands on the person's screen; absent where no page is on screen. */
  view?: (board: string) => Promise<IPageView | null>;
  /** The whole project as a ZIP: set where the person may change it. */
  archives: boolean;
  /** «Перенести на другой инстанс»: opens the pack export of this project; absent where it is not offered. */
  transfer?: () => void;
}

export interface IDownloadItem {
  id: string;
  icon: string;
  label: string;
  /** A second line: what the file is, or why it cannot be made now. */
  hint?: string;
  disabled?: boolean;
  /** A separator above it. */
  sep?: boolean;
  /** Absent for commands that just open another dialog. */
  jobKey?: string;
  pick: () => void | Promise<unknown>;
}

/** What a design's page or a video's scene is called in the menu. */
export const DOWNLOAD_UNIT = { page: 'page', scene: 'scene' } as const;
export type TDownloadUnit = (typeof DOWNLOAD_UNIT)[keyof typeof DOWNLOAD_UNIT];

const LABELS = {
  page: {
    pdf: 'next.download.pagePdf',
    html: 'next.download.pageHtml',
    png: 'next.download.pagePng',
    all: 'next.download.allPdf',
  },
  scene: {
    pdf: 'next.download.scenePdf',
    html: 'next.download.sceneHtml',
    png: 'next.download.scenePng',
    all: 'next.download.allScenesPdf',
  },
} as const satisfies Record<TDownloadUnit, Record<'pdf' | 'html' | 'png' | 'all', string>>;

const run = (of: IProjectDownloadsOf, format: TDeckExport, board?: string) =>
  format === DECK_EXPORT.pdf
    ? downloadPdf(of.machine, of.artifact, board)
    : runDeckExport(of.machine, of.artifact, format, { board }).catch(() => undefined);

/** A picture or a PDF of a page as the person has it open: their device, their settings, this moment. */
const runView = (of: IProjectDownloadsOf, format: 'pdf' | 'png', board: string) => {
  const { view } = of;
  if (!view) return run(of, format, board);
  if (format === DECK_EXPORT.pdf) return downloadPdf(of.machine, of.artifact, board, () => view(board));
  return view(board)
    .then((now) => runDeckExport(of.machine, of.artifact, format, { board, view: now ?? undefined }))
    .catch(() => undefined);
};

/** The downloads of one page (or scene): PDF, one HTML file, a picture. */
export const pageDownloads = (
  of: IProjectDownloadsOf,
  board: string,
  unit: TDownloadUnit,
): IDownloadItem[] => [
  {
    id: 'page-pdf',
    jobKey: JSON.stringify([of.machine, of.artifact, 'page-pdf', board]),
    icon: 'file-text',
    label: t(LABELS[unit].pdf),
    pick: () => runView(of, DECK_EXPORT.pdf, board),
  },
  {
    id: 'page-html',
    jobKey: JSON.stringify([of.machine, of.artifact, 'page-html', board]),
    icon: 'file-code',
    label: t(LABELS[unit].html),
    pick: () => run(of, DECK_EXPORT.html, board),
  },
  {
    id: 'page-png',
    jobKey: JSON.stringify([of.machine, of.artifact, 'page-png', board]),
    icon: 'image',
    label: t(LABELS[unit].png),
    pick: () => runView(of, DECK_EXPORT.png, board),
  },
];

/** The whole project as a ZIP: the pages, notes and comments with the boards. */
export const bundleDownload = (of: IProjectDownloadsOf): IDownloadItem => ({
  id: 'bundle',
  jobKey: JSON.stringify([of.machine, of.artifact, 'bundle']),
  icon: 'files',
  label: t('next.download.bundle'),
  sep: true,
  pick: () => run(of, DECK_EXPORT.bundle),
});

/** The project with its design system as one pack, to open on another instance. */
export const transferDownload = (transfer: () => void): IDownloadItem => ({
  id: 'transfer',
  icon: 'share',
  label: t('next.pack.transfer'),
  pick: transfer,
});

/** A design's or a video's downloads, in the menu's order: the page on screen, every page, the project. */
export const projectDownloads = (
  of: IProjectDownloadsOf,
  unit: TDownloadUnit = DOWNLOAD_UNIT.page,
): IDownloadItem[] => {
  const items: IDownloadItem[] = of.board === null ? [] : pageDownloads(of, of.board, unit);
  items.push({
    id: 'all-pdf',
    jobKey: JSON.stringify([of.machine, of.artifact, 'all-pdf']),
    icon: 'files',
    label: t(LABELS[unit].all),
    sep: items.length > 0,
    pick: () => run(of, DECK_EXPORT.pdf),
  });
  items.push(...offlineDownload(of.machine, of.artifact, of.title ?? of.artifact));
  if (of.archives) items.push(bundleDownload(of));
  if (of.archives && of.transfer) items.push(transferDownload(of.transfer));
  return items;
};

// A page can be downloaded from multiple menus. Keep the lock across dismissals and remounts.
const pending = createKeyedStore<string, true>();

const pickDownload = async ({ disabled, jobKey, pick }: IDownloadItem) => {
  if (disabled || (jobKey && pending.has(jobKey))) return;
  if (jobKey) pending.set(jobKey, true);
  try {
    await pick();
  } finally {
    if (jobKey) pending.delete(jobKey);
  }
};

export const DownloadRow = ({
  item,
  close,
  tabIndex,
}: {
  item: IDownloadItem;
  close?: () => void;
  tabIndex?: number;
}) => {
  const busy = useKey(pending, item.jobKey ?? null);
  const props = {
    className: 'hx-cmenu__item hx-download-row',
    'aria-busy': busy,
    'data-busy': busy,
    'aria-disabled': item.disabled || busy,
    onClick: () => {
      if (item.disabled || busy) return;
      if (!item.jobKey) close?.();
      void pickDownload(item);
    },
    children: (
      <>
        {busy ? <Spinner /> : <Icon name={item.icon} size="sm" />}
        <span className="hx-cmenu__txt">
          {item.label}
          {item.hint && <span className="hx-cmenu__hint hx-cmenu__hint--wrap">{item.hint}</span>}
        </span>
      </>
    ),
  };
  return close ? (
    <button type="button" role="menuitem" tabIndex={tabIndex} {...props} />
  ) : (
    <Menu.Item {...props} disabled={item.disabled} closeOnClick={!item.jobKey} />
  );
};

export interface IProjectDownloadMenuProps {
  items: readonly IDownloadItem[];
  /** The control it opens from; absent for a menu opened at a point (`anchor`, `open`). */
  trigger?: ReactElement;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  anchor?: { getBoundingClientRect: () => DOMRect };
  side?: 'bottom' | 'top';
  align?: 'start' | 'end';
}

/** The downloads as a menu: beside its control on a wide window, a bottom sheet on the phone. */
export const ProjectDownloadMenu = ({
  items,
  trigger,
  open,
  onOpenChange,
  anchor,
  side = 'bottom',
  align = 'end',
}: IProjectDownloadMenuProps) => {
  const actions = useMenuActions();
  return (
    <MenuRoot actionsRef={actions} open={open} onOpenChange={onOpenChange}>
      {trigger && <Menu.Trigger render={trigger} />}
      <MenuPanel
        actions={actions}
        className="hx-cmenu hx-dlmenu"
        label={t('next.download.label')}
        side={side}
        align={align}
        sideOffset={6}
        anchor={anchor}
      >
        {items.map((item) => (
          <Fragment key={item.id}>
            {item.sep && <Menu.Separator className="hx-cmenu__sep" />}
            <DownloadRow item={item} />
          </Fragment>
        ))}
      </MenuPanel>
    </MenuRoot>
  );
};
