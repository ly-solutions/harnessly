// The move of a chat to another machine, for whoever starts it: the dialog («Перенести») and the move that waits for the
// agent («Перенести после ответа»). The waiting one is the page's: it lives through another chat on screen and a reload
// of the tab, and ends with the tab; the dialog says so. The machine has the last word on whether its agent is done, and
// what the person agreed to is checked again before the chat goes: files that can no longer come along stop the move
// with the reason, they are never left behind silently.
import {
  fetchMoveStatus,
  fetchMoveTargets,
  MoveError,
  postMove,
  type IMoved,
  type IMoveTarget,
} from '@/next/features/chat-move/api';
import { filesPlan, filesText, reasonOf, type TMoveFiles } from '@/next/features/chat-move/plan';
import { modelOf, pickerAgentOf, supportedEffort } from '@/next/features/composer/agents';
import { createKeyedStore } from '@/next/core/store';
import Router from '@/platform/router';
import { goTo, parseRoute, ROUTE } from '@/next/routes/routes';
import { refreshCentral } from '@/next/stores/central';
import { conversationsStore } from '@/next/stores/conversations';
import { machinesStore } from '@/next/stores/machines';
import type { AgentStateKind, ConvId, MachineId } from '@/next/protocol/v2';
import { toast } from '@/next/ui/toast';
import { t } from '@/next/i18n';

/** Where each chat went on, as far as the page has asked; null: it is still here. */
export const movedStore = createKeyedStore<string, IMoved | null>();

/** What the person agreed to. */
export interface ICarry {
  opId: string;
  machine: MachineId;
  conv: string;
  target: MachineId;
  /** The target as the sentences call it. */
  called: string;
  provider: 'claude' | 'codex';
  profile: string;
  model: string;
  files: TMoveFiles;
}

export const WAIT = { waiting: 'waiting', moving: 'moving', failed: 'failed' } as const;

export interface IWaitingCarry extends ICarry {
  state: (typeof WAIT)[keyof typeof WAIT];
  reason?: string;
}

/** The moves that wait for their chat's agent, by the chat. */
export const waitingStore = createKeyedStore<string, IWaitingCarry>();

/** The states the agent is at work in, or waits for the person's answer in. */
const AT_WORK: ReadonlySet<AgentStateKind> = new Set<AgentStateKind>([
  'starting',
  'working',
  'waiting-question',
  'waiting-permission',
]);
export const atWork = (k: AgentStateKind | undefined): boolean => k !== undefined && AT_WORK.has(k);

const KEPT = 'hx.move.waiting';
/** The machine said the agent is not done (or did not answer): it is asked again this much later. */
const AGAIN_MS = 5_000;
const SEEN_WAIT_MS = 10_000;
const SEEN_STEP_MS = 150;

// ---- the move itself

/** The depth of thinking the chat has, when the model there takes it. */
const effortOn = (c: ICarry) => {
  const wanted = conversationsStore.get(c.conv as ConvId)?.model?.effort ?? null;
  const agent = pickerAgentOf(
    machinesStore.get(c.target)?.machine.agents ?? [],
    c.provider,
    c.profile || null,
  );
  return agent ? supportedEffort(modelOf(agent, c.model), wanted) : null;
};

/** Moves the chat and remembers where it went; rejects with the reason, the chat then is as it was. */
export const carryChat = async (c: ICarry, target: IMoveTarget, withChanges: boolean): Promise<IMoved> => {
  const withoutFiles = c.files === 'none';
  const effort = effortOn(c);
  const result = await postMove({
    opId: c.opId,
    machineId: c.machine,
    convId: c.conv,
    targetMachineId: c.target,
    provider: c.provider,
    ...(c.profile ? { profile: c.profile } : {}),
    model: { id: c.model, ...(effort ? { effort } : {}) },
    withoutFiles,
    ...(withChanges ? { withChanges: true } : {}),
    ...(target.nativeCodex && !withoutFiles && c.provider === 'codex' && !c.profile
      ? { nativeCodex: true }
      : {}),
  });
  const moved: IMoved = {
    toMachine: result.targetMachineId,
    toName: result.targetName,
    toConv: result.convId,
    at: Date.now(),
  };
  movedStore.set(c.conv, moved);
  // The one list puts the new chat in this one's place.
  void refreshCentral();
  return moved;
};

/** The new chat arrives on its own machine's channel; the page opens it once it has come (or after a while, anyway). */
const waitForChat = async (id: string): Promise<void> => {
  for (
    let waited = 0;
    waited < SEEN_WAIT_MS && conversationsStore.get(id as ConvId) === undefined;
    waited += SEEN_STEP_MS
  ) {
    await new Promise((resolve) => setTimeout(resolve, SEEN_STEP_MS));
  }
};

const onScreen = (conv: string): boolean => {
  const route = parseRoute(Router.asPath);
  return route.kind === ROUTE.chat && route.id === conv;
};

/** Opens the new chat where the person is in the old one; elsewhere says it is there, and lets them be. */
export const arrive = async (conv: string, moved: IMoved, called: string): Promise<void> => {
  const text = t('next.moveVm.moved', { machine: called });
  if (onScreen(conv)) {
    await waitForChat(moved.toConv);
    if (onScreen(conv)) {
      goTo({ kind: ROUTE.chat, id: moved.toConv });
      toast(text, {
        tone: 'success',
        action: { label: t('next.moveVm.openOld'), onClick: () => goTo({ kind: ROUTE.chat, id: conv }) },
      });
      return;
    }
  }
  toast(text, {
    tone: 'success',
    action: { label: t('next.moveVm.open'), onClick: () => goTo({ kind: ROUTE.chat, id: moved.toConv }) },
  });
};

// ---- the move that waits

const running = new Set<string>();
const timers = new Map<string, ReturnType<typeof setTimeout>>();

const keep = (): void => {
  try {
    // One that failed is the person's to start again: a reload shows nothing of it and moves nothing.
    const list = [...waitingStore.values()]
      .filter((c) => c.state !== WAIT.failed)
      .map(({ state: _state, reason: _reason, ...c }) => c);
    if (list.length > 0) sessionStorage.setItem(KEPT, JSON.stringify(list));
    else sessionStorage.removeItem(KEPT);
  } catch {
    // A private window without storage: the move waits until the page is reloaded.
  }
};

const put = (carry: IWaitingCarry | null, conv: string): void => {
  clearTimeout(timers.get(conv));
  timers.delete(conv);
  if (carry) waitingStore.set(conv, carry);
  else waitingStore.delete(conv);
  keep();
};

const later = (conv: string): void => {
  clearTimeout(timers.get(conv));
  timers.set(
    conv,
    setTimeout(() => void attempt(conv), AGAIN_MS),
  );
};

const attempt = async (conv: string): Promise<void> => {
  const carry = waitingStore.get(conv);
  if (!carry || carry.state !== WAIT.waiting || running.has(conv)) return;
  if (atWork(conversationsStore.get(conv as ConvId)?.state.k)) return; // its next state brings us back
  running.add(conv);
  /** Called off, or asked for anew, while the machines were answering. */
  const gone = () => waitingStore.get(conv)?.opId !== carry.opId;
  try {
    const { source, targets } = await fetchMoveTargets(carry.machine, conv);
    if (gone()) return;
    if (source.busy || source.offline) {
      later(conv);
      return;
    }
    const target = targets.find((x) => x.machineId === carry.target);
    if (!target?.ok) throw new Error((target && reasonOf(target)) ?? t('next.moveVm.reason.offline'));
    const plan = filesPlan(source, target, carry.files);
    if (plan.withoutFiles && carry.files === 'all') throw new Error(filesText(plan.why));
    put({ ...carry, state: WAIT.moving }, conv);
    const moved = await carryChat(carry, target, plan.withChanges);
    put(null, conv);
    await arrive(conv, moved, carry.called);
  } catch (failure) {
    if (gone()) return;
    const code = failure instanceof MoveError ? failure.code : '';
    if (code === 'moved') {
      // The same move went through before (a reload in the middle of it, a second copy of the tab).
      put(null, conv);
      movedStore.set(conv, (await fetchMoveStatus(carry.machine, conv)).moved);
      return;
    }
    if (code === 'agent_working' || code === 'changed' || code === 'move_running' || code === 'network') {
      put({ ...carry, state: WAIT.waiting }, conv);
      later(conv);
      return;
    }
    const reason = failure instanceof Error && failure.message ? failure.message : t('next.moveVm.failed');
    put({ ...carry, state: WAIT.failed, reason }, conv);
    if (!onScreen(conv))
      toast(t('next.moveVm.waitFailed', { machine: carry.called }), {
        tone: 'error',
        description: reason,
        action: { label: t('next.moveVm.open'), onClick: () => goTo({ kind: ROUTE.chat, id: conv }) },
      });
  } finally {
    running.delete(conv);
  }
};

let listening = false;
const listen = (): void => {
  if (listening) return;
  listening = true;
  conversationsStore.subscribeAll((changed) => {
    for (const conv of waitingStore.keys()) if (changed.has(conv as ConvId)) void attempt(conv);
  });
};

/** Moves the chat as soon as its agent is done. */
export const carryLater = (carry: ICarry): void => {
  listen();
  put({ ...carry, state: WAIT.waiting }, carry.conv);
  void attempt(carry.conv);
};

/** Calls a waiting move off; one that is under way finishes. */
export const dropCarry = (conv: string): void => {
  if (waitingStore.get(conv)?.state !== WAIT.moving) put(null, conv);
};

const isCarry = (v: unknown): v is ICarry => {
  const c = v as Partial<Record<keyof ICarry, unknown>> | null;
  return (
    typeof c === 'object' &&
    c !== null &&
    (['opId', 'machine', 'conv', 'target', 'called', 'provider', 'profile', 'model'] as const).every(
      (k) => typeof c[k] === 'string',
    ) &&
    (c.files === 'all' || c.files === 'none')
  );
};

/** Takes up the moves that waited when the tab was reloaded; once a page. */
export const resumeCarries = (): void => {
  if (listening) return;
  listen();
  let list: unknown = null;
  try {
    list = JSON.parse(sessionStorage.getItem(KEPT) ?? '[]');
  } catch {
    // Not ours or cut short: nothing waits.
  }
  for (const c of Array.isArray(list) ? list.filter(isCarry) : []) {
    waitingStore.set(c.conv, { ...c, state: WAIT.waiting });
    // The chats come first: a state kept from before the reload says little, the machine is asked anyway.
    later(c.conv);
  }
};
