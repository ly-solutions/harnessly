import { ChatResults, useChatResults } from './chat-results';
import { lazy, Suspense, useLayoutEffect } from 'react';
import { pageClock } from '@/next/core/clock';
import { createKeyedStore, useKey } from '@/next/core/store';
import { hubJson, runtimeJson } from '@/next/core/net/runtime-json';
import { platformPath } from '@/next/core/net/machine';
import type { IPaneIntent } from '@/next/features/pane/intents';
import type { IRoutine, IRoutinesList } from '@/next/features/routines/api';
import { t } from '@/next/i18n';
import type { ConvId, Entry, MachineId } from '@/next/protocol/v2';
import { entryStore, feedStore } from '@/next/stores/conversation';
import { conversationsStore } from '@/next/stores/conversations';
import { machinesStore, useMachine } from '@/next/stores/machines';
import { chatPaneOf, chatPanes, useChatPane, type IChatPane } from '@/next/stores/pane-state';
import Icon from '@/next/ui/icon';

const AutomationCard = lazy(async () => ({
  default: (await import('@/next/features/routines/automation-card')).AutomationCard,
}));

const linked = createKeyedStore<ConvId, { machine: MachineId; snapshot: IRoutinesList }>();

// A reload sent after either CLI or MCP creation shares the pane's existing channel. The
// runtime lifts opens to parent chats. A lifted reload must never link a child's automation.
const listeners = new Map<ConvId, (machine: MachineId, id: string) => void>();
export const syncAutomationIntents = (machine: MachineId, chat: ConvId, intents: readonly IPaneIntent[]) => {
  const latest = intents.findLast(
    ({ command }) =>
      command.kind === 'open' &&
      command.tab === 'app' &&
      command.target === 'harnessly.routines' &&
      command.reload &&
      !command.from,
  );
  if (latest) listeners.get(chat)?.(machine, latest.id);
};

// The hub authenticates the viewer independently of machine access. Never fall back to
// machine credentials on a refusal. A standalone installation has only its local runtime.
const readList = (machine: MachineId, signal: AbortSignal) =>
  machine === 'local'
    ? runtimeJson<IRoutinesList>(machine, platformPath('/routines'), { signal, cache: 'no-store' })
    : hubJson<IRoutinesList>('/automations/routines', { signal, cache: 'no-store' });

// A transcript, a restored tab and a tool's arguments are only hints to re-read the owner's list.
const automationSignal = (entry?: Entry) => {
  if (entry?.t === 'user') return entry.text.includes('<automation-intent>');
  if (entry?.t !== 'tool') return false;
  return /(?:^|[^a-z0-9])routine_(?:create|update|delete)\b|\broutine\s+(?:create|update|delete)\b/i.test(
    [entry.tool, entry.summary, entry.call?.command].join(' '),
  );
};

// Older CLI saves may carry the layout tab returned for this chat by the runtime.
const linksFor = (chat: ConvId, routines: IRoutine[], legacyTab: string | null): IRoutine[] =>
  routines
    .filter((r) => {
      const origin = r.routine?.chatId;
      if (!origin || !r.id) return false;
      if (origin === chat) return true;
      return origin === legacyTab && origin.startsWith('tab-') && !conversationsStore.has(origin as ConvId);
    })
    .sort((a, b) => Date.parse(b.createdAt) - Date.parse(a.createdAt));

const allowed = (machine: MachineId, chat: ConvId) => {
  const view = machinesStore.get(machine);
  const feed = feedStore.get(chat);
  return (
    !!view &&
    view.machine.mine !== false &&
    conversationsStore.get(chat)?.machineId === machine &&
    feed?.machineId === machine &&
    feed.source === 'live' &&
    feed.loaded &&
    !feed.error
  );
};

const seenIds = (pane: IChatPane): string[] =>
  Array.isArray(pane.view.automationSeen)
    ? pane.view.automationSeen.filter((id): id is string => typeof id === 'string')
    : [];

export const placeAutomation = (
  pane: IChatPane,
  id: string,
  automatic: boolean,
  phone: boolean,
  found: readonly string[] = [id],
): IChatPane => {
  const seen = seenIds(pane);
  if (automatic && seen.includes(id)) return pane;
  // Synced tabs are visible to other devices. Keep the selection and seen IDs only in the
  // local pane, and never let a reload change what the person is reading.
  const existing = pane.tabs.find((tab) => tab.kind === 'automation');
  const behind = automatic && (phone || pane.open || pane.maxed);
  const reading = behind && existing && pane.active === existing.id && pane.open;
  const view = {
    ...pane.view,
    automationSeen: [...new Set([...seen, ...found.slice(0, 100).reverse()])].slice(-100),
    automationSelection: reading ? (pane.view.automationSelection ?? id) : id,
  };
  if (automatic && existing && (!seen.length || reading)) return { ...pane, view };
  const tab = existing ?? { kind: 'automation' as const, id: 'automation' };
  return {
    ...pane,
    view,
    tabs: existing ? pane.tabs : [...pane.tabs, tab],
    open: !behind || pane.open,
    active: behind ? pane.active : tab.id,
    unread: behind ? [...new Set([...pane.unread, tab.id])] : pane.unread.filter((x) => x !== tab.id),
  };
};

const show = (machine: MachineId, chat: ConvId, id: string, automatic = false, phone = false) => {
  const current = linked.get(chat);
  if (
    !allowed(machine, chat) ||
    current?.machine !== machine ||
    !current.snapshot.routines.some((r) => r.id === id)
  )
    return;
  chatPanes.update(chat, machine, (pane) =>
    placeAutomation(
      pane,
      id,
      automatic,
      phone,
      current.snapshot.routines.map((r) => r.id),
    ),
  );
};

// A single lookup for the visible chat also covers old/trimmed transcripts and missed
// signals. Empty chats have no polling loop. A live widget and its pane share one reader.
export function useAutomationChat(
  machine: MachineId | null,
  chat: ConvId | null,
  phone: boolean,
  legacyTab: string | null = null,
) {
  const showResults = useKey(conversationsStore, chat)?.automationResults;
  useChatResults(machine, chat, legacyTab, !!showResults, allowed);
  const machineView = useMachine(machine);
  const own = !!machineView && machineView.machine.mine !== false;
  useLayoutEffect(() => {
    if (!machine || !chat || !own || !allowed(machine, chat)) return;
    const clock = pageClock();
    let stopped = false;
    let timer: unknown = null;
    let request: AbortController | null = null;
    let again = false;
    let failures = 0;
    let signalId: string | null = null;
    let expecting = seenIds(chatPaneOf(chat)).length > 0;

    const visible = () => !stopped && !document.hidden && allowed(machine, chat);
    const cancelTimer = () => {
      if (timer !== null) clock.clearTimeout(timer);
      timer = null;
    };
    const schedule = (ms: number) => {
      cancelTimer();
      if (visible()) timer = clock.setTimeout(() => void refresh(), ms);
    };
    const refresh = async () => {
      if (!visible()) return;
      if (request) {
        again = true;
        return;
      }
      const controller = new AbortController();
      request = controller;
      try {
        const list = await readList(machine, controller.signal);
        if (!visible() || controller.signal.aborted) return;
        const links = linksFor(chat, list.routines ?? [], legacyTab);
        failures = 0;

        linked.set(chat, { machine, snapshot: { defaultModel: list.defaultModel, routines: links } });
        if (links.length) {
          const latest = links[0].id;
          if (!seenIds(chatPaneOf(chat)).includes(latest)) show(machine, chat, latest, true, phone);
        }
      } catch {
        if (controller.signal.aborted) return;
        failures++;
        if (!stopped) {
          expecting ||= !!linked.get(chat)?.snapshot.routines.length;
          linked.delete(chat);
        }
      } finally {
        if (request === controller) {
          request = null;
          if (again) schedule(200);
          else if (failures > 0 && failures <= 3 && expecting) schedule(5000 * failures);
          else if (linked.get(chat)?.snapshot.routines.length) schedule(30000);
          again = false;
        }
      }
    };
    const invalidate = () => {
      expecting = true;
      failures = 0;
      if (request) again = true;
      else schedule(200);
    };
    listeners.set(chat, (source, id) => {
      if (source !== machine || signalId === id) return;
      signalId = id;
      invalidate();
    });
    // Older runtimes have no reload. Keep the tool/CLI hint, and recheck when the
    // turn settles in case its first step arrived before the hub committed the write.
    const stopEntries = entryStore.subscribeAll((changes) => {
      for (const k of changes) {
        if (!k.startsWith(chat + ' ') || !automationSignal(entryStore.get(k))) continue;
        invalidate();
        break;
      }
    });
    let state = conversationsStore.get(chat)?.state.k;
    const stopChat = conversationsStore.subscribeKey(chat, () => {
      const next = conversationsStore.get(chat)?.state.k;
      if (expecting && state === 'working' && next !== state) {
        invalidate();
        expecting = false;
      }
      state = next;
    });
    const resume = () => {
      if (!visible()) {
        // A runtime may change while this page sleeps, even if the earlier list was empty.

        cancelTimer();
        request?.abort();
        request = null;
        again = false;
        return;
      }
      schedule(200);
    };
    document.addEventListener('visibilitychange', resume);
    window.addEventListener('online', resume);
    // Debounce rapid chat switches before doing the historical lookup.
    schedule(300);
    return () => {
      stopped = true;
      listeners.delete(chat);
      stopEntries();
      stopChat();
      document.removeEventListener('visibilitychange', resume);
      window.removeEventListener('online', resume);
      cancelTimer();
      request?.abort();
      linked.delete(chat);
    };
  }, [machine, chat, own, phone, legacyTab]);
}

interface IProps {
  machine: MachineId;
  chat: ConvId;
}
const useSnapshot = ({ machine, chat }: IProps) => {
  const result = useKey(linked, chat);
  return result?.machine === machine && allowed(machine, chat) ? result.snapshot : undefined;
};

export const AutomationWidget = ({ machine, chat }: IProps) => {
  const snapshot = useSnapshot({ machine, chat });
  return (
    <>
      <ChatResults machine={machine} chat={chat} allowed={allowed} />
      {snapshot?.routines.map((r) => (
        <button
          key={r.id}
          type="button"
          className="hx-rta hx-rta--automation"
          data-view="result"
          onClick={() => show(machine, chat, r.id)}
        >
          <span className="hx-rta__top">
            <span className="hx-rta__ic">
              <Icon name="workflow" size="sm" />
            </span>
            <strong className="hx-rta__name">{r.name}</strong>
            <span className="hx-rta__at">
              <Icon name="panel-right" size="sm" />
            </span>
          </span>
          {r.routine.words && <span className="hx-rta__line">{r.routine.words}</span>}
          <span className="hx-rta__top">
            {t('next.automation.open')}
            <span className="hx-rta__chip">
              {t(r.enabled ? 'next.automation.enabled' : 'next.automation.paused')}
            </span>
          </span>
        </button>
      )) ?? null}
    </>
  );
};

export const AutomationPane = ({ machine, chat }: IProps) => {
  const selection = useChatPane(chat).view.automationSelection;
  const snapshot = useSnapshot({ machine, chat });
  const id = typeof selection === 'string' ? selection : snapshot?.routines[0]?.id;
  if (!id || !snapshot?.routines.some((r) => r.id === id))
    return <p role="status">{t('next.automation.unavailable')}</p>;
  return (
    <Suspense fallback={null}>
      <AutomationCard key={id} machine={machine} id={id} snapshot={snapshot} />
    </Suspense>
  );
};
