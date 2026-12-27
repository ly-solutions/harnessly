// How a view opens a chat and stays where it is (pane.open "beside:<id>", and the chats that "resume:" and "new:" start):
// - an app's own page with a chat beside it (/apps/<id>?chat=…): the chat beside it changes, the layout stays;
// - an app's own page alone (kept open on a second screen, say): the chat goes to the page of this browser the person
//   was in last, over a BroadcastChannel; a new tab opens when there is none, and this page goes to the chat when the
//   browser refuses one;
// - a pane tab of a chat: this page goes to the chat, and the app's tab opens in its pane too.
import { appBasePath } from '@/platform/config';
import { goTo, ROUTE, routePath } from '@/next/routes/routes';
import { openConversation } from '@/next/features/app-views/agents';
import { chatPanes, queueRequest } from '@/next/stores/pane-state';
import { createConversation, deleteConversation, resumeConversation, stopTerminal } from '@/next/commands';
import { conversationsStore } from '@/next/stores/conversations';
import { failureText, settled } from '@/next/bindings/outcome';
import { BridgeError } from '@/next/features/app-views/bridge';
import { defaultCwdStore } from '@/next/stores/projects';
import { PROVIDERS, type ConvId, type MachineId, type Provider } from '@/next/protocol/v2';

const CHANNEL = 'hx-chat-handoff';
const ASK_MS = 250;
const CHAT = 'tab-[A-Za-z0-9_-]{1,100}';
const CHAT_ID = new RegExp(`^${CHAT}$`);
const BESIDE = new RegExp(`^beside:(${CHAT})$`);
const STOP = new RegExp(`^stop(!?):(${CHAT})$`);
const RESUME = new RegExp(`^resume:(${CHAT})$`);
const NEW = new RegExp(`^new:(${PROVIDERS.join('|')}):([\\w.:-]{1,128})$`);

type Msg =
  | { t: 'who'; ask: string }
  | { t: 'here'; ask: string; from: string; focus: number }
  | { t: 'go'; to: string; id: string };

const me = Math.random().toString(36).slice(2);

// The chats an app's own page moved to because its view asked: the page keeps the view as it is for them (no new
// session, no reload) and only tells it which chat is beside it now.
const viewSwitches = new Set<string>();
export const switchedByView = (appId: string, chat: string | null) =>
  chat !== null && viewSwitches.has(`${appId}|${chat}`);
let lastFocus = 0;

const appPage = (): string | null => {
  const m = /^\/apps\/([^/?#]+)/.exec(
    window.location.pathname.slice(appBasePath().replace(/\/+$/, '').length),
  );
  return m ? decodeURIComponent(m[1] ?? '') : null;
};
const onAppPage = () => appPage() !== null;

const channel = (): BroadcastChannel | null => {
  try {
    return typeof BroadcastChannel === 'undefined' ? null : new BroadcastChannel(CHANNEL);
  } catch {
    return null;
  }
};

/** Answers other pages of this browser: a page with chats says when it was in focus last, and takes a chat it is given. */
export const listenChatHandoff = (): (() => void) => {
  const ch = channel();
  if (!ch) return () => {};
  if (document.hasFocus()) lastFocus = Date.now();
  const focused = () => {
    lastFocus = Date.now();
  };
  window.addEventListener('focus', focused);
  ch.onmessage = (event: MessageEvent<Msg>) => {
    const m = event.data;
    if (!m || typeof m !== 'object') return;
    if (m.t === 'who' && !onAppPage())
      ch.postMessage({ t: 'here', ask: m.ask, from: me, focus: lastFocus } satisfies Msg);
    if (m.t === 'go' && m.to === me && CHAT_ID.test(m.id)) {
      goTo({ kind: ROUTE.chat, id: m.id });
      window.focus();
    }
  };
  return () => {
    window.removeEventListener('focus', focused);
    ch.close();
  };
};

/** The page's record of a conversation a view names; the commands go to the machine that holds it. */
const held = (id: string) => {
  const record = conversationsStore.get(id as ConvId);
  if (!record) throw new BridgeError('invalid_params', 'no such conversation on this page');
  return record;
};

/** What the machine answered no with, in words: the view shows it. */
const refused = (e: unknown) => new BridgeError('policy_blocked', e instanceof Error ? e.message : String(e));

/**
 * The targets of pane.open that open a chat beside the view or manage one (the bridge has checked agents.read and
 * agents.manage). `beside:<id>` opens a conversation. `resume:<id>` wakes a stopped one (its agent starts) and opens it.
 * `new:<provider>:<project id or ->` starts one in that project, or in the machine's default folder for `-`, and opens it.
 * `stop:<id>` ends a conversation's terminal (`stop!:<id>` also when its agent works); its history stays and the next
 * message resumes it. A conversation nobody wrote to yet has nothing to resume on, so the machine will not stop it: it is
 * deleted instead (it holds nothing to lose). False for a target that is none of these.
 */
export const openWork = async (target: string, appId: string, machine: MachineId): Promise<boolean> => {
  const beside = BESIDE.exec(target)?.[1];
  if (beside) {
    held(beside);
    return openChat(beside, appId);
  }
  const stop = STOP.exec(target);
  if (stop?.[2]) {
    const { id, machineId, lastTurn } = held(stop[2]);
    const stopped = await stopTerminal(machineId, id, stop[1] === '!').done;
    if (stopped.k !== 'failed') return true;
    const { failure } = stopped;
    if (failure.r !== 'refused' || failure.code !== 'unsupported' || lastTurn !== null)
      throw refused(failureText(failure));
    await settled(deleteConversation(machineId, id, true)).catch((e: unknown) => {
      throw refused(e);
    });
    return true;
  }
  const wake = RESUME.exec(target)?.[1];
  if (wake) {
    const { id, machineId } = held(wake);
    // a chat whose agent is on already answers no: it opens all the same
    await resumeConversation(machineId, id).done.catch(() => undefined);
    return openChat(id, appId);
  }
  const fresh = NEW.exec(target);
  if (fresh?.[1] && fresh[2]) {
    const cwd = defaultCwdStore.get(machine);
    const where = fresh[2] !== '-' ? { projectId: fresh[2] } : cwd ? { cwd } : null;
    if (!where) throw new BridgeError('host_unavailable', 'the machine named no default folder');
    const created = createConversation(machine, { where, provider: fresh[1] as Provider, model: null });
    const id = await created.conversation;
    if (!id) throw refused('the conversation did not start');
    return openChat(id, appId);
  }
  return false;
};

/** Opens chat id for the view of app appId, in the way that view is shown (see the top of the file). */
export const openChat = async (id: string, appId: string): Promise<boolean> => {
  if (!CHAT_ID.test(id)) return false;
  const page = appPage();
  if (page === null) {
    // The pane of the chat it goes to mounts after the move: what waits for the chat is placed when it does.
    chatPanes.update(id, null, (pane) => queueRequest(pane, { k: 'app', target: appId, reload: false }));
    goTo({ kind: ROUTE.chat, id });
    return true;
  }
  if (new URLSearchParams(window.location.search).get('chat')) {
    viewSwitches.add(`${page}|${id}`);
    goTo({ kind: ROUTE.app, id: page, chat: id });
    return true;
  }
  const ch = channel();
  const href = `${appBasePath().replace(/\/+$/, '')}${routePath({ kind: ROUTE.chat, id })}`;
  // A new tab, or this page itself when the browser refuses one.
  const open = () => {
    if (!window.open(href, 'hx-main')) openConversation(id as ConvId);
  };
  if (!ch) {
    open();
    return true;
  }
  const ask = Math.random().toString(36).slice(2);
  const pages: { from: string; focus: number }[] = [];
  ch.onmessage = (event: MessageEvent<Msg>) => {
    const m = event.data;
    if (m && m.t === 'here' && m.ask === ask && m.from !== me) pages.push({ from: m.from, focus: m.focus });
  };
  ch.postMessage({ t: 'who', ask } satisfies Msg);
  await new Promise((resolve) => setTimeout(resolve, ASK_MS));
  const best = pages.sort((a, b) => b.focus - a.focus)[0];
  if (best) ch.postMessage({ t: 'go', to: best.from, id } satisfies Msg);
  else open();
  ch.close();
  return true;
};
