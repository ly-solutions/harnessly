import useBoardFrame from '@/hooks/use-board-frame';
import { lazy, useEffect, useMemo, useState, type ReactNode } from 'react';
import { ExternalLink, Shapes } from 'lucide-react';

import ChangesTab, { CommitView, isCommitTarget } from '@/components/agents/inspector/changes-tab';
import { FileViewerContent } from '@/components/agents/inspector/file-viewer';
import * as EconomicsIsland from '@/components/agents/inspector/economics-island';
import { PANE_KINDS, TOOL_ORDER } from '@/components/agents/pane/pane-registry';
import useLinkMeta from '@/hooks/use-link-meta';
import usePaneData from '@/hooks/use-pane-data';

import { fileKindOf, type IViewableFile } from '@/lib/hl-artifacts';
import { boardFrameUrlOf, isPaneDocPath } from '@/lib/hl-doc-path';
import { gitlabRefOf } from '@/lib/hl-gitlab-ref';
import { paneKeyOf, usePane } from '@/lib/hl-pane-store';

import { closeTab, openTab, retitleTab, type IPaneTab, type TPaneTabKind } from '@/lib/hl-pane-tabs';
import type { ITab } from '@/types/terminal';
import { t } from '@/lib/i18n';

// Each tab's view comes in its own chunk the first time it shows, not with the page: the pane draws them under a
// Suspense (next/legacy/pane.tsx). What the hook itself calls (a tab's title, closing a shell) stays imported here.
const DocViewer = lazy(() => import('@/components/agents/docs/doc-viewer'));
const PeersTab = lazy(() => import('@/components/agents/inspector/peers-tab'));
const GitLabTab = lazy(() => import('@/components/agents/inspector/gitlab-tab'));
const ChangePane = lazy(() => import('@/next/legacy/change').then((m) => ({ default: m.ChangePane })));
const TaskTab = lazy(() => import('@/components/agents/pane/task-tab'));
const GalleryView = lazy(() => import('@/components/agents/gallery/gallery-view'));
const VaultTab = lazy(() => import('@/components/agents/vault/vault-tab'));

// What the old tools of a conversation's right pane show in their tabs, and the state behind them (`hl-pane-store`).
// Everything else the pane has is the new interface's own (next/features/pane).

const baseName = (path: string): string => path.replace(/\/+$/, '').split('/').at(-1) || path;

interface IDocTabProps {
  /** The reader's path of the document (`/agents/docs/<slug>`). */
  path: string;
  /** The tab is the one in front: a viewer behind another tab asks the portal for nothing. */
  active: boolean;
  onTitle: (title: string) => void;
}

/**
 * A document or a board as a tab: the viewer itself, drawn by the panel, with its comments and versions.
 * Not a frame with the reader's page in it, which brought the platform's own bar and its back-to-conversations link into the panel.
 */
const DocTab = ({ path, active, onTitle }: IDocTabProps) => {
  const [version, setVersion] = useState<string | null>(null);
  return (
    <DocViewer
      slug={baseName(path)}
      embedded
      visible={active}
      versionSha={version}
      onVersionChange={setVersion}
      onTitle={onTitle}
    />
  );
};

interface IBoardTabProps {
  /** `boardFrameUrlOf`: the board's own address with its key. */
  url: string;
  title: string;
  onTitle: (title: string) => void;
}

/**
 * A board as a tab: the board itself by the address the conversation gave, key and all. It does not go
 * through the reader, which knows only boards bound to a conversation; the board lets this platform frame it.
 */
const BoardTab = ({ url, title, onTitle }: IBoardTabProps) => {
  const meta = useLinkMeta(url);
  const known = meta?.kind === 'artifact' && meta.title ? meta.title : null;
  useEffect(() => {
    if (known) onTitle(known);
  }, [known, onTitle]);
  const shown = known ?? title;
  const src = useBoardFrame(url);
  return (
    <div className="td-app" data-embedded>
      <header className="td-bar">
        <span className="td-bar-kind" aria-hidden="true">
          <Shapes />
        </span>
        <div className="td-bar-title">
          <h1 title={shown}>{shown}</h1>
        </div>
        <div className="td-bar-actions">
          <a
            className="td-icon"
            href={url}
            target="_blank"
            rel="noreferrer"
            title={t('pane.conversationPane.openInBrowser')}
            aria-label={t('pane.conversationPane.openInBrowser')}
          >
            <ExternalLink />
          </a>
        </div>
      </header>
      <div className="td-body">
        <main className="td-canvas">
          {src && (
            <iframe
              className="td-board"
              data-testid="board-frame"
              src={src}
              title={shown}
              allow="clipboard-read; clipboard-write; fullscreen"
              referrerPolicy="no-referrer"
            />
          )}
        </main>
      </div>
    </div>
  );
};

export const usePaneContents = (tab: ITab | null, provider: string) => {
  const [pane, update] = usePane(paneKeyOf('agent', tab?.id ?? null, null));
  const data = usePaneData(tab);
  const { sessionName, jsonlPath, entries, links, workPaths, peerMessages } = data;
  const tabId = tab?.id ?? null;
  const mentionedMrs = useMemo(
    () => links.filter((link) => link.group === 'mr').map((link) => link.url),
    [links],
  );
  const economicsVisible = EconomicsIsland.useIslandVisible(tab, provider);
  const available = (kind: TPaneTabKind): boolean => {
    if (PANE_KINDS[kind].agentOnly && !tab) return false;
    if (kind === 'changes') return !!sessionName;
    if (kind === 'economics') return economicsVisible;
    return true;
  };
  const tools = TOOL_ORDER.filter(available);

  const open = (kind: TPaneTabKind, target: string | null = null, title: string | null = null) =>
    update((state) => openTab(state, kind, target, { title }));
  const close = (paneTab: IPaneTab) => update((state) => closeTab(state, paneTab.id));
  const openCommit = (target: string, title: string) => open('changes', target, title);
  const openMr = (url: string, title: string) => open('gitlab', url, title);
  const openTask = (key: string, title: string | null) => open('task', key, title);

  const content = (paneTab: IPaneTab): ReactNode => {
    if (!available(paneTab.kind))
      return <p className="tw-rpane-muted">{t('pane.conversationPane.unavailable')}</p>;
    switch (paneTab.kind) {
      case 'files': {
        if (!paneTab.target) return null;
        const file: IViewableFile = {
          path: paneTab.target,
          kind: fileKindOf(paneTab.target),
          origin: 'mentioned',
          timestamp: 0,
        };
        return (
          <FileViewerContent
            file={file}
            files={[file]}
            onNavigate={(next) =>
              update((state) =>
                closeTab(openTab(state, 'files', next.path, { title: baseName(next.path) }), paneTab.id),
              )
            }
            heading={(name) => (
              <h3 className="tw-rpane-file-name" title={name}>
                {name}
              </h3>
            )}
          />
        );
      }
      case 'artifacts':
        if (!paneTab.target) return null;
        if (boardFrameUrlOf(paneTab.target) === paneTab.target) {
          return (
            <BoardTab
              key={paneTab.target}
              url={paneTab.target}
              title={paneTab.title ?? t('pane.conversationPane.board')}
              onTitle={(title) => update((state) => retitleTab(state, paneTab.id, title))}
            />
          );
        }
        return isPaneDocPath(paneTab.target) ? (
          <DocTab
            key={paneTab.target}
            path={paneTab.target}
            active={pane.activeId === paneTab.id}
            onTitle={(title) => update((state) => retitleTab(state, paneTab.id, title))}
          />
        ) : (
          <p className="tw-rpane-muted">{t('pane.conversationPane.unsupportedAddress')}</p>
        );
      case 'changes':
        if (!sessionName) return null;
        return paneTab.target && isCommitTarget(paneTab.target) ? (
          <CommitView target={paneTab.target} title={paneTab.title} sessionName={sessionName} tabId={tabId} />
        ) : (
          <ChangesTab
            paths={workPaths}
            sessionName={sessionName}
            tabId={tabId}
            jsonlPath={jsonlPath}
            onOpenCommit={openCommit}
            conversationId={tabId}
          />
        );
      case 'gitlab':
        return paneTab.target && gitlabRefOf(paneTab.target) ? (
          <ChangePane url={paneTab.target} chatId={tabId} />
        ) : (
          <GitLabTab paths={workPaths} jsonlPath={jsonlPath} mentioned={mentionedMrs} onOpenMr={openMr} />
        );
      case 'peers':
        return <PeersTab messages={peerMessages} />;
      case 'economics':
        return <EconomicsIsland.Island tab={tab} provider={provider} expanded />;
      case 'gallery':
        return <GalleryView entries={entries} tabId={tabId} />;
      case 'task':
        return <TaskTab taskKey={paneTab.target} onOpenTask={openTask} />;
      case 'vault':
        return <VaultTab />;
      default:
        return null;
    }
  };

  return { pane, update, data, tools, open, close, content };
};
