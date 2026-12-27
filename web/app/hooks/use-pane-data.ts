import { useMemo } from 'react';
import useConversationSources from '@/hooks/use-conversation-sources';
import useSameValue from '@/hooks/use-same-value';
import useTabMetadataStore from '@/hooks/use-tab-metadata-store';
import useTimelineSnapshotStore from '@/hooks/use-timeline-snapshot-store';
import { collectPeerMessages } from '@/lib/hl-artifacts';
import type { ITab } from '@/types/terminal';

const EMPTY: never[] = [];

/** The timeline of a conversation with its links and work paths. */
const usePaneSources = (tab: ITab | null) => {
  const sessionName = tab?.sessionName ?? null;
  const snapshot = useTimelineSnapshotStore((s) => (sessionName ? s.bySession[sessionName] : undefined));
  const cwd = useTabMetadataStore((s) => (tab ? s.metadata[tab.id]?.cwd : undefined)) ?? tab?.cwd ?? null;
  const entries = snapshot?.entries ?? EMPTY;
  const jsonlPath = snapshot?.jsonlPath ?? null;
  // The transcript's links are asked for as soon as the tab names it, not only once the timeline has loaded it: the
  // runtime's first read of a long transcript takes seconds, and the panel should find the answer ready.
  const sourcePath = jsonlPath ?? tab?.agentState?.jsonlPath ?? null;
  const { links, workPaths, complete, failed, reload } = useConversationSources(
    sourcePath,
    cwd,
    entries,
    snapshot?.links,
    snapshot?.activity,
  );
  const shownLinks = useSameValue(links);
  return {
    sessionName,
    jsonlPath,
    cwd,
    entries,
    links: shownLinks,
    workPaths,
    loaded: snapshot !== undefined,
    complete,
    failed,
    reload,
  };
};

/** What the right panel and its summary show of a conversation: its timeline, links and correspondence. */
const usePaneData = (tab: ITab | null) => {
  const sources = usePaneSources(tab);
  const { entries } = sources;
  // Rebuilt from the whole timeline on every message; kept while their content is the same, so the tabs do not re-render.
  const peerMessages = useSameValue(useMemo(() => collectPeerMessages(entries), [entries]));
  return { ...sources, peerMessages };
};

export default usePaneData;
