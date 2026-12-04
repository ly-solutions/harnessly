// A document of a type an installed app adds, /designly/doc/<id>: asks the runtime what to open it with (kinds/open, which
// also brings an older document up to the app's format) and shows the app's editor in it, through the same frame as any
// view, with the document as its target. A document that may only be read shows the editor in read-only mode, with a line saying why;
// one whose app is missing says that instead.
import { useEffect, useMemo, useState, type ReactNode } from 'react';
import ModeButton from '@/next/features/designly/mode-button';
import { MODE_KIND, modeStateKey, useDesignMode } from '@/next/features/designly/design-mode';
import type { ISiteMode } from '@/next/features/designly/site-view';
import AppFrame from '@/next/features/app-views/app-frame';
import { useInstalledApps } from '@/next/features/app-views/api';
import AppStage from '@/next/features/app-main/app-stage';
import { startFolder } from '@/next/bindings/home-composer';
import { useSiteStage } from '@/next/bindings/site-stage';
import { useStageRead } from '@/next/bindings/read-while-visible';
import { useConversation, useConversationList } from '@/next/stores/conversations';
import { useDefaultCwd } from '@/next/stores/projects';
import { NeedsApp, ReadOnly } from '@/next/features/app-doc/app-doc-notice';
import {
  loadKindDocs,
  openKindDocument,
  type IKindDoc,
  type IKindOpen,
} from '@/next/features/app-catalog/api';
import type { ConvId, MachineId } from '@/next/protocol/v2';
import { goTo, ROUTE, routePath } from '@/next/routes/routes';
import { useTabTitle } from '@/next/stores/tabs';
import { t } from '@/next/i18n';

const isConvId = (id: string): id is ConvId => id.startsWith('tab-');

export interface IAppDocPageProps {
  machine: MachineId;
  id: string;
  /** The chat the document was opened from: its mode is that chat's (design-mode); null: the address's. */
  chat?: string | null;
  /** The editing mode (`?edit=1`); without it the document is looked at, as read-only. */
  edit?: boolean;
  /** Turns the editing mode on or off (the address keeps it). */
  onMode?: (edit: boolean) => void;
  onOpenDrawer: () => void;
}

/** What the runtime said, or why it could not; null while it is asked. */
type TOpening = { k: 'opened'; open: IKindOpen; doc: IKindDoc | null } | { k: 'failed'; message: string };

/**
 * The document's editor as it stands in a page or a pane: the app's editor view in a frame with the document as its
 * target (in read-only mode when the document may only be read), or why there is none. `title` is the document's, once known.
 */
export const useAppDocStage = (
  machine: MachineId,
  id: string,
  conversation: ConvId | null,
  /** Looked at, not edited: the editor is shown as for a person who may only read. */
  looking = false,
): { title: string | null; stage: ReactNode; mayEdit: boolean } => {
  const { list, error } = useInstalledApps(machine);
  const [opening, setOpening] = useState<TOpening | null>(null);

  useEffect(() => {
    let live = true;
    // The title comes from the list of documents; the opening is what decides, so a list that fails does not stop it.
    Promise.all([openKindDocument(machine, id), loadKindDocs(machine).catch(() => [] as IKindDoc[])]).then(
      ([open, docs]) =>
        live && setOpening({ k: 'opened', open, doc: docs.find((d) => d.document === id) ?? null }),
      (e: Error) => live && setOpening({ k: 'failed', message: e.message }),
    );
    return () => {
      live = false;
    };
  }, [machine, id]);

  // A document made of Sinopia's own site has no app view to show: its address opens it in Sinopia's editor,
  // so a link to it from anywhere lands in its app's place.
  const madeOfSite = opening?.k === 'opened' && opening.open.extends === 'site';
  useEffect(() => {
    if (madeOfSite)
      goTo({ kind: ROUTE.site, id, ...(conversation ? { chat: conversation } : {}) }, { replace: true });
  }, [madeOfSite, id, conversation]);
  const doc = opening?.k === 'opened' ? opening.doc : null;
  const title = doc?.title ?? null;
  const say = (text: string) => ({
    title,
    stage: <p className="hx-appview__error">{text}</p>,
    mayEdit: false,
  });

  if (error) return say(error);
  if (opening === null || list === null)
    return { title, stage: <div className="hx-appview__wait" aria-busy="true" />, mayEdit: false };
  if (opening.k === 'failed') return say(`${t('next.appdoc.failed')}: ${opening.message}`);

  const { open } = opening;
  if (madeOfSite)
    return { title, stage: <div className="hx-appview__wait" aria-busy="true" />, mayEdit: false };
  if (open.needsApp && open.reason === 'extend-not-allowed') return say(t('next.appdoc.extendNotAllowed'));
  if (open.needsApp) {
    return {
      title,
      mayEdit: false,
      stage: <NeedsApp app={doc?.kindTitle ?? open.kind} onOpenApps={() => goTo({ kind: ROUTE.apps })} />,
    };
  }

  const app = list.apps.find((a) => a.id === open.app) ?? null;
  const view = app?.views.find((v) => v.id === open.editor) ?? null;
  if (!app || !view || !open.target?.startsWith('sinopia.')) return say(t('next.appdoc.noView'));
  // A document that may only be read still shows the editor, told so: it draws the document and offers no way to change it.
  const readOnly = open.readOnly === true;
  return {
    title,
    mayEdit: !readOnly,
    stage: (
      <>
        {readOnly && <ReadOnly code={open.code} reason={open.reason} />}
        <AppFrame
          machine={machine}
          app={app}
          view={view}
          target={open.target as `sinopia.${string}`}
          viewPort={list.viewPort}
          conversation={conversation}
          document={id}
          readOnly={readOnly || looking}
        />
      </>
    ),
  };
};

const AppDocPage = ({
  machine: screen,
  id,
  chat = null,
  edit = false,
  onMode,
  onOpenDrawer,
}: IAppDocPageProps) => {
  const fromChat = chat !== null && isConvId(chat) ? chat : null;
  const record = useConversation(fromChat);
  const machine = record?.machineId ?? screen;
  const chats = useConversationList(machine);
  const defaultCwd = useDefaultCwd(machine);
  const [asked, setMode] = useDesignMode({ conv: chat, id, edit, onMode });
  const address = useMemo(() => ({ kind: ROUTE.appDoc, id }) as const, [id]);
  const site = useSiteStage({
    machine,
    design: `doc:${id}`,
    fromChat,
    dir: record?.cwd ?? startFolder(chats, machine, defaultCwd ?? null),
    tied: [],
    title: id,
    pageUrl: '',
    port: null,
    keep: true,
    app: { address, onCreated: () => undefined },
  });
  useStageRead(site);
  const { title, stage, mayEdit } = useAppDocStage(
    machine,
    id,
    site.conv ?? null,
    onMode !== undefined && !asked,
  );
  // A document is looked at unless the editing is asked for; one that may not be changed has no way into it (its line
  // says why).
  const mode: ISiteMode | null = (() => {
    if (!onMode) return null;
    const state = t(modeStateKey(MODE_KIND.doc, asked));
    if (asked) return { state, editing: true, action: { onClick: () => setMode(false), ask: false } };
    return { state, editing: false, action: mayEdit ? { onClick: () => setMode(true), ask: false } : null };
  })();
  useTabTitle(routePath({ kind: ROUTE.appDoc, id }), title);
  return (
    <AppStage
      title={title ?? ''}
      lead={mode && <ModeButton mode={mode} />}
      stage={site}
      frame={stage}
      inspector={null}
      menu={[]}
      toolPane={null}
      onOpenDrawer={onOpenDrawer}
    />
  );
};

export default AppDocPage;
