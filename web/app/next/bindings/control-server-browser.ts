// One ordinary prompt in the selected chat. This does not grant capabilities or sandbox the agent.
import Router from '@/platform/router';
import { runCommand } from '@/next/commands/run';
import { nextUnsent } from '@/next/commands/send-line';
import { uuidv7 } from '@/next/core/ids';
import { runtimeSocket } from '@/next/core/net/machine';
import { BROWSER_LOCATION_VIEW, OPEN_URL_VIEW } from '@/next/features/browser/open-in-agent-browser';
import { loadConversationProfiles } from '@/next/features/browser/profiles-api';
import { parseBrowserMessage } from '@/next/features/pane/agent-browser-frame';
import type { ConvId, MachineId } from '@/next/protocol/v2';
import { parseRoute, ROUTE } from '@/next/routes/routes';
import { connectionStore } from '@/next/stores/connection';
import { queueStore } from '@/next/stores/conversation';
import { conversationsStore } from '@/next/stores/conversations';
import { readGeneration } from '@/next/stores/kept-reads';
import { hasFeature } from '@/next/stores/machines';
import { chatPaneOf, chatPanes } from '@/next/stores/pane-state';

const pending = new Set<ConvId>();
const unavailable = 'Серверный браузер недоступен. Задача не отправлена.';
const uncertain = 'Нет подтверждения от сервера. Проверьте чат. Повторной отправки не было.';

// Read the panel's availability only. No tab.new, tab.select, login, retries or profile changes.
function browserReady(machine: MachineId, id: ConvId, profile: string): Promise<boolean> {
  return new Promise((resolve) => {
    const ws = new WebSocket(runtimeSocket(`/api/agent-browser?conv=${encodeURIComponent(id)}`, machine));
    const timer = window.setTimeout(() => finish(false), 15000);
    function finish(ok: boolean) {
      window.clearTimeout(timer);
      ws.onclose = ws.onerror = ws.onmessage = null;
      ws.close();
      resolve(ok);
    }
    ws.onerror = ws.onclose = () => finish(false);
    ws.onmessage = ({ data }) => {
      if (typeof data !== 'string') return;
      const msg = parseBrowserMessage(data);
      if (msg?.t !== 'status') return;
      if (msg.state === 'up') finish(msg.profile?.id === profile);
      else if (msg.state === 'down' || msg.state === 'error') finish(false);
    };
  });
}

export async function queueServerBrowser(
  id: ConvId,
  machine: MachineId,
  words: string,
  linked: () => boolean,
): Promise<string> {
  if (!/[\p{L}\p{N}]/u.test(words) || words.length > 2000 || /^[\s\p{Cf}]*[!/]/u.test(words))
    return 'Укажите задачу для серверного браузера обычным текстом до 2000 символов.';
  if (pending.has(id)) return 'Предыдущая отправка ещё не подтверждена.';
  const generation = readGeneration();
  function refusal() {
    const route = parseRoute(Router.asPath);
    const chat = conversationsStore.get(id);
    if (
      generation !== readGeneration() ||
      route.kind !== ROUTE.chat ||
      route.id !== id ||
      !chat ||
      chat.test ||
      chat.machineId !== machine
    )
      return 'Чат изменился. Задача не отправлена.';
    if (linked()) return 'Сначала снимите связь этого чата с компьютером.';
    if (connectionStore.get(machine)?.k !== 'live' || !hasFeature(machine, 'agent-browser'))
      return unavailable;
    const queue = queueStore.get(id);
    if (
      (chat.state.k !== 'idle' && chat.state.k !== 'ready') ||
      !queue ||
      queue.paused ||
      queue.items.length ||
      nextUnsent(machine, id)
    )
      return 'Дождитесь свободного чата с пустой очередью.';
    const view = chatPaneOf(id, machine).view;
    if (view[OPEN_URL_VIEW] || view['browser-login-tab']) return 'Сначала завершите текущий запрос браузера.';
    return null;
  }
  pending.add(id);
  try {
    const reason = refusal();
    if (reason) return reason;
    const profiles = await loadConversationProfiles(machine, id).catch(() => null);
    if (!profiles) return unavailable;
    const { current } = profiles;
    if (!current.id || current.kind !== 'managed') return 'Нужен уже выбранный серверный профиль этого чата.';
    const changed = refusal();
    if (changed) return changed;
    if (!(await browserReady(machine, id, current.id).catch(() => false))) return unavailable;
    const stale = refusal();
    if (stale) return stale;
    const location = chatPaneOf(id, machine).view[BROWSER_LOCATION_VIEW];
    const clientId = uuidv7();
    const text =
      'Работай только в серверном браузере текущего чата через chrome_* без device. ' +
      'Используй выбранный профиль. Не меняй профиль, не переключай и не закрывай существующие вкладки. ' +
      'Не переноси cookies, не запрашивай доступы, не используй компьютер или локальный браузер. ' +
      'Если это невозможно, остановись и сообщи причину. Задача пользователя:\n' +
      words;
    // sendMessage parks and retries unconfirmed sends. This one must leave exactly once.
    const result = await runCommand(
      machine,
      'send',
      { clientId, conversationId: id, text, attachmentIds: [], kind: 'prompt', mode: 'queue' },
      clientId,
    ).done;
    if (result.k !== 'done') return result.failure.r === 'refused' ? 'Сервер отклонил задачу.' : uncertain;
    if (generation === readGeneration() && conversationsStore.get(id)?.machineId === machine && !linked()) {
      chatPanes.update(id, machine, (pane) =>
        pane.view[BROWSER_LOCATION_VIEW] !== location ||
        pane.view[OPEN_URL_VIEW] ||
        pane.view['browser-login-tab']
          ? pane
          : {
              ...pane,
              view: { ...pane.view, [BROWSER_LOCATION_VIEW]: 'machine' },
            },
      );
    }
    return 'Сервер принял задачу в очередь.';
  } finally {
    pending.delete(id);
  }
}
