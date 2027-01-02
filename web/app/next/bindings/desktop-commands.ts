import type { ConvId, MachineId, DesktopOrigin } from '@/next/protocol/v2';
import { nativeShellNow } from '@/next/lib/native/native';
import { sendMessage } from '@/next/commands';
import { readGeneration } from '@/next/stores/kept-reads';
import { sendModeNow } from '@/next/stores/chat-state';
import { conversationsByActivity, conversationsStore } from '@/next/stores/conversations';
import { chatPaneOf, chatPanes } from '@/next/stores/pane-state';
import { requestOf } from '@/next/features/pane/intents';
import { goTo, parseRoute, ROUTE } from '@/next/routes/routes';
import Router from '@/platform/router';
import { quickSettings } from './voice-quick';
import { applyPreference, openSettings, settingFailure } from './control-settings';
import { controlBoard } from './control-target';
import { controlCommand, uniqueTitle } from './control-words';
import {
  supportsNativePane,
  BROWSER_LOCATION_VIEW,
  OPEN_URL_VIEW,
} from '@/next/features/browser/open-in-agent-browser';

export const needChat = 'Сначала откройте нужный чат.';

let linked: { chat: string; machine: string; device: string } | null = null;
export function linkControl(link: typeof linked) {
  linked = link && { ...link };
}
export function controlOrigin(chat: string, machine: string): DesktopOrigin | undefined {
  return linked?.chat === chat && linked.machine === machine
    ? { device: linked.device, computer: true }
    : undefined;
}

// Capture the original grant before any voice routing, merging or confirmation.
// A new arm, even on the same device, cannot authorize an older utterance.
export type TVoiceControl = (chat: ConvId, machine: MachineId) => DesktopOrigin | undefined;
export function captureVoiceControl(chat: ConvId | null, machine: MachineId): TVoiceControl {
  const grant = linked;
  const path = Router.asPath;
  const generation = readGeneration();
  return (id, host) => {
    if (
      !grant ||
      grant !== linked ||
      id !== chat ||
      host !== machine ||
      generation !== readGeneration() ||
      Router.asPath !== path
    )
      return;
    const route = parseRoute(path);
    const current = conversationsStore.get(id);
    if (
      route.kind !== ROUTE.chat ||
      route.id !== id ||
      !current ||
      current.test ||
      current.machineId !== host
    )
      return;
    return controlOrigin(id, host);
  };
}

export function sendControlText(chat: ConvId, machine: MachineId, text: string) {
  const current = conversationsStore.get(chat);
  if (!current || current.test || current.machineId !== machine || !text.trim()) return false;
  const desktop = controlOrigin(chat, machine);
  sendMessage(machine, {
    conversationId: chat,
    text,
    ...(desktop ? { desktop } : {}),
    mode: sendModeNow(chat),
  });
  return true;
}

async function desktopSettings(text: string, home: MachineId | null) {
  const route = parseRoute(Router.asPath);
  const plan = quickSettings(text, route.kind === ROUTE.site && !!route.edit);
  if (!plan) return null;
  const action = plan.actions[0];
  if (!action) return plan.say;
  if (action.do === 'open' && action.page === 'settings') {
    if (!openSettings(action.section)) return 'Не удалось открыть настройки.';
    await nativeShellNow()?.call('desktop.call', { op: 'control.reveal', args: {} });
    return plan.say;
  }
  // An unconfirmed write is handled here too. Never retry by sending it to the chat.
  return (await applyPreference(action, home).catch(() => false)) ? plan.say : settingFailure;
}

export async function desktopWords(
  text: string,
  home: MachineId | null,
  focus?: (id: ConvId) => void,
  fromPerson = true,
  voiceControl?: TVoiceControl,
): Promise<string | null> {
  const command = controlCommand(text);
  if (command?.kind === 'guest-browser') {
    const shell = nativeShellNow();
    const route = parseRoute(Router.asPath);
    const chat = route.kind === ROUTE.chat ? conversationsStore.get(route.id as ConvId) : undefined;
    const offline = 'Запустите чистый браузер из панели управления в этом чате.';
    if (!shell?.has('desktop.control') || !chat || chat.test || controlOrigin(chat.id, chat.machineId))
      return offline;
    const { id, machineId } = chat;
    const generation = readGeneration(),
      path = Router.asPath;
    try {
      const { queueGuestBrowser } = await import('./control-guest-browser');
      const selected = (await shell.call('desktop.call', {
        op: 'control.guest',
        args: { chat: id, machine: machineId },
      })) as { origin?: string; device?: string } | null;
      if (
        !selected?.device ||
        !selected.origin ||
        generation !== readGeneration() ||
        path !== Router.asPath ||
        controlOrigin(id, machineId)
      )
        return offline;
      const queued = await queueGuestBrowser(id, machineId, {
        action: 'guest',
        chat: id,
        machine: machineId,
        device: selected.device,
        origin: selected.origin,
        text: command.words,
      });
      return queued ? 'Задача для чистого браузера в очереди.' : 'Отправка не подтверждена. Проверьте чат.';
    } catch {
      return 'Отправка не подтверждена. Проверьте чат.';
    }
  }
  if (command?.kind === 'server-browser') {
    const route = parseRoute(Router.asPath);
    const chat = route.kind === ROUTE.chat ? conversationsStore.get(route.id as ConvId) : undefined;
    if (!chat || chat.test) return 'Сначала откройте нужный чат.';
    const { id, machineId } = chat;
    const generation = readGeneration();
    const isLinked = () => !!controlOrigin(id, machineId);
    if (isLinked()) return 'Сначала снимите связь этого чата с компьютером.';
    try {
      const { queueServerBrowser } = await import('./control-server-browser');
      if (generation !== readGeneration()) return 'Аккаунт изменился. Задача не отправлена.';
      return await queueServerBrowser(id, machineId, command.words, isLinked);
    } catch {
      return 'Нет подтверждения от сервера. Проверьте чат. Повторной отправки не было.';
    }
  }
  const native = nativeShellNow();
  if (!native?.has('desktop.control')) return null;
  if (!command) return desktopSettings(text, home);
  const op = (name: string, args: Record<string, unknown> = {}) =>
    native.call('desktop.call', { op: name, args });
  const initialPath = Router.asPath;
  const route = parseRoute(initialPath);
  const c = route.kind === ROUTE.chat ? conversationsStore.get(route.id as ConvId) : undefined;
  const current = c && !c.test ? c : undefined;
  if (command.kind === 'console') {
    if (!current) return needChat;
    if (!fromPerson) return 'Чтобы открыть консоль проекта, произнесите команду ещё раз.';
    const generation = readGeneration();
    const same = () =>
      generation === readGeneration() &&
      Router.asPath === initialPath &&
      conversationsStore.get(current.id)?.machineId === current.machineId;
    try {
      const { openPaneShell } = await import('./pane-shell');
      const status = (await op('control.active')) as { active?: boolean } | null;
      if (!same() || status?.active !== true) return 'Проверьте текущий чат.';
      // Exactly the same reuse/create path as the local button. No keystrokes or shell text.
      const selected = await openPaneShell(current.machineId, current.id, 'reuse', current.id, same);
      if (!same()) return 'Чат изменился. Проверьте консоль в исходном чате.';
      const pane = chatPaneOf(current.id, current.machineId);
      if (
        !selected ||
        !pane.open ||
        pane.active !== selected ||
        !pane.tabs.some((tab) => tab.kind === 'shell' && tab.id === selected)
      )
        return 'Не удалось подтвердить открытие консоли проекта.';
      await op('control.reveal', { mark: 'pane', chat: current.id });
      return 'Консоль проекта открыта.';
    } catch {
      return 'Не удалось подтвердить открытие консоли проекта.';
    }
  }
  if (command.kind === 'pane') {
    if (!current) return needChat;
    const { id, machineId } = current;
    if (command.tab === 'terminal') {
      const [{ terminalRuns }, { canOpenTerminal }] = await Promise.all([
        import('./shell-model'),
        import('./pane-shell'),
      ]);
      if (initialPath !== Router.asPath || !canOpenTerminal(machineId)) return 'Терминал сейчас недоступен.';
      if (!terminalRuns(current)) return 'Терминал агента закрыт. Можно открыть консоль проекта.';
    }
    const open = command.tab !== 'close';
    const request = open ? requestOf({ kind: 'open', tab: command.tab }) : null;
    if (open && !request) return 'Инструмент недоступен.';
    chatPanes.update(id, machineId, (pane) => ({ ...pane, open }));
    if (request) chatPanes.queue(id, machineId, request);
    await op('control.reveal', open ? { mark: 'pane', chat: id } : {});
    return open ? 'Открываю в панели.' : 'Панель закрыта.';
  }
  if (command.kind === 'stop') {
    await op('control.stop');
    return 'Остановлено.';
  }
  if (command.kind === 'computer') {
    if (!current) return needChat;
    const { id, machineId } = current;
    if (!controlOrigin(id, machineId)) {
      const generation = readGeneration();
      const status = await op('control.help', { chat: id, machine: machineId }).catch(() => null);
      if (
        initialPath !== Router.asPath ||
        generation !== readGeneration() ||
        conversationsStore.get(id)?.machineId !== machineId
      )
        return 'Чат изменился. Команда не отправлена.';
      return typeof status === 'string' && status.trim()
        ? status
        : 'В параметрах управления откройте „Компьютер“ и свяжите текущий чат.';
    }
    if (voiceControl && !voiceControl(id, machineId))
      return 'Привязка изменилась. Повторите команду в нужном чате.';
    if (!command.words) return 'Этот чат уже связан с компьютером.';
    // Preserve the user's words, the chat's provider and gates. A voice turn never grants a device.
    sendControlText(id, machineId, text);
    return 'Передал задачу в текущий чат.';
  }
  if (command.kind === 'chat' || command.kind === 'window') {
    const found = command.name
      ? uniqueTitle(
          conversationsByActivity()
            .filter((x) => !x.test)
            .map((x) => ({ id: x.id, title: x.title || '' })),
          command.name,
        )
      : current;
    if (!found) {
      if (!command.name) return needChat;
      if (await op('control.find', { title: command.name, window: command.kind === 'window' }))
        return 'Открываю чат.';
      return 'Не нашёл единственный чат. Уточните название.';
    }
    if (command.kind === 'window') {
      await op('chat.window', { chat: found.id });
      return 'Чат в отдельном окне.';
    }
    focus?.(found.id);
    goTo({ kind: ROUTE.chat, id: found.id });
    await op('control.reveal', { mark: 'chat', chat: found.id });
    return 'Открываю чат.';
  }
  if (command.kind === 'page' || command.kind === 'locate') {
    if (!current) return needChat;
    if (!fromPerson) return 'Повторите команду для страницы.';
    if (
      command.kind === 'locate' &&
      (!command.text.trim() || command.text.length > 120 || /[\p{Cc}]/u.test(command.text))
    )
      return 'Укажите короткую фразу для поиска.';
    const action = command.kind === 'locate' ? 'find' : command.action;
    const started = await op('control.page', {
      chat: current.id,
      action,
      ...(command.kind === 'locate' ? { text: command.text } : {}),
    }).catch(() => false);
    if (started !== true) return 'Команда недоступна на текущей странице.';
    return {
      find: 'Ищу на странице.',
      next: 'Следующее совпадение.',
      previous: 'Предыдущее совпадение.',
      clear: 'Поиск закрыт.',
      top: 'К началу страницы.',
      bottom: 'К концу страницы.',
      back: 'Назад.',
      forward: 'Вперёд.',
      reload: 'Обновляю страницу.',
    }[action];
  }
  if (command.kind === 'scroll') {
    if (!current) return needChat;
    return (await op('control.scroll', { chat: current.id, direction: command.direction }))
      ? 'Прокручиваю.'
      : 'Сначала покажите страницу в браузере этого чата.';
  }
  if (command.kind === 'browser') {
    if (!current) return needChat;
    if (!supportsNativePane(native)) return 'Включите браузер этого компьютера в настройках приложения.';
    chatPanes.update(current.id, current.machineId, (pane) => {
      const existing = pane.tabs.find((t) => t.kind === 'agent-browser');
      const id = existing?.id ?? 'agent-browser';
      return {
        ...pane,
        open: true,
        active: id,
        tabs: existing ? pane.tabs : [...pane.tabs, { kind: 'agent-browser', id }],
        unread: pane.unread.filter((t) => t !== id),
        view: {
          ...pane.view,
          [BROWSER_LOCATION_VIEW]: 'mac',
          [OPEN_URL_VIEW]: command.url ? { url: command.url, at: Date.now() } : null,
        },
      };
    });
    await op('control.reveal', { mark: 'pane', chat: current.id });
    return 'Открываю браузер в панели.';
  }
  if (command.kind === 'design') {
    if (!command.name) {
      goTo({ kind: ROUTE.designly });
      await op('control.reveal');
      return 'Открываю Синопию.';
    }
    const machine =
      current?.machineId ?? (route.kind === ROUTE.site ? (route.machine as MachineId) : undefined) ?? home;
    if (!machine) return 'Выберите машину проекта.';
    const { fetchLibrary } = await import('@/next/features/designly/api');
    const { designs } = await fetchLibrary(machine);
    const design = uniqueTitle(designs, command.name);
    if (!design) return 'Уточните название проекта Синопии.';
    const board = command.page ? uniqueTitle(design.boards, command.page) : undefined;
    if (command.page && !board) return 'Уточните название страницы.';
    if (command.edit && (design.role === 'comment' || design.role === 'view'))
      return 'Нет прав на редактирование проекта.';
    goTo({
      kind: ROUTE.site,
      id: design.id,
      machine,
      edit: command.edit,
      ...(board ? { page: board.path } : {}),
    });
    await op('control.reveal');
    return 'Открываю проект.';
  }
  if (command.kind === 'edit' || command.kind === 'undo') {
    if (route.kind !== ROUTE.site || !route.edit) return 'Откройте доску в редакторе Синопии.';
    if (!fromPerson) return 'Повторите команду для доски.';
    const generation = readGeneration();
    const board = controlBoard(route.id, route.machine);
    if (!board) return 'Выберите одну открытую доску.';
    if (route.page && board.file.split('/').at(-1) !== route.page)
      return 'Дождитесь открытия выбранной страницы.';
    const selection = command.kind === 'edit' ? board.selection() : null;
    const { quickEdit, undoQuickEdit } = await import('@/next/features/voice-live/api');
    if (
      generation !== readGeneration() ||
      board !== controlBoard(route.id, route.machine) ||
      Router.asPath !== initialPath ||
      (selection !== null && selection !== board.selection())
    )
      return 'Доска сменилась. Повторите команду.';
    const result =
      command.kind === 'undo'
        ? await undoQuickEdit(board.machine, board.file)
        : await quickEdit(board.machine, {
            file: board.file,
            chat: board.chat ?? undefined,
            selection: selection ?? '',
            ask: command.words,
          });
    return result.changed ? result.said || 'Доска обновлена.' : 'Правка не применена.';
  }
  return null;
}
