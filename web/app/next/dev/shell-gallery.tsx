// The gallery of the shell (`?dev=shell`, only where the installation has next-ui): the sidebar, header, notification
// centre, toasts, search, dialogs and the pane on made-up data, each state reachable by the address, for screenshots
// and timing runs. The data lives here; every action answers after a pause, and the ones marked so fail once.
//
//   ?dev=shell                         the shell with a chat open
//   &route=home                        the greeting instead
//   &list=loading|empty|error          the sidebar's list states
//   &rail=1                            the desktop sidebar folded
//   &open=search|notif|newproject|resume|pane|drawer|toast   a layer open on load
//   &term=1                           the agent's terminal panel under the chat
//   &slow=1                            every action takes 4 s (the «longer than usual» state)
//   &favs=none                         the favorites with nothing pinned (the empty state)
//   &favs=load|load-old                a page load replayed: the browser's copy, the machine's layout, the
//                                      cluster's list with the person's layout, a machine's own list; load-old feeds
//                                      the layout as the page did before (no wait). window.__favLoad counts the motion
//   &tabs=1|many                       the strip of chat tabs over the window (many: more than fit)
//   &max=1                             the pane open «во всю ширину»
//   &paneTabs=many                     more tabs in the pane's strip, one with a long title
//   &health=ok|warn|critical           the machine's own verdict (default warn): its dot, banner, card and notification
//   &theme=light|dark&lang=ru|en       the look and the language of the texts that are keys
//   &route=doc|board                   an app's object in Sinopia's stage (appstage-demo.tsx), the chat at
//   &place=chat|right|float|island     the left edge (default), the right one, a window or the field
//   &space=1                           the object as a space: the field over it keeps the bottom free
//   &route=dot                         Metis Sense stream: pinned first in the nav, its messages and field
//   &voice=speak|listen|think          a talk going on in «Очередь сообщений v2» away from it: its row
//                                      lit in the sidebar and the bar on top; &head=face the other head
import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from 'react';
import DotPage from '@/next/features/dot/dot-page';
import {
  FIELD_FLOOR,
  setVoiceExpanded,
  setVoiceField,
  type TFieldFloor,
} from '@/next/features/voice-live/field';
import ChatHeader from '@/next/features/header/chat-header';
import NotificationCenter, { type INotification } from '@/next/features/notifications/notification-center';
import { notificationsFromChats } from '@/next/features/notifications/from-chats';
import { notificationsFromMachines } from '@/next/features/notifications/from-machines';
import { alertOf, cardOf, choiceOf } from '@/next/bindings/shell-model';
import { pinLocale } from '@/next/i18n';
import type {
  ConvId,
  HealthIssue,
  HealthLevel,
  MachineId,
  MachineLoad,
  MessageHit,
} from '@/next/protocol/v2';
import type { MachineView } from '@/next/stores/machines';
import { toast, ToastHost } from '@/next/ui/toast';
import SearchDialog from '@/next/features/search/search-dialog';
import { CHAT_SCOPES, messageGroups, recentChats, searchChats } from '@/next/features/search/search-chats';
import { foldText } from '@/next/features/search/highlight';
import AppFrame from '@/next/features/shell/app-frame';
import { AppStageDemo, type TDemoKind, type TDemoPlace } from '@/next/dev/appstage-demo';
import ChatStage from '@/next/features/shell/chat-stage';
import TabStrip, { PACE, type IStripTab } from '@/next/features/shell/tab-strip';
import Greeting from '@/next/features/shell/greeting';
import PaneDrawer from '@/next/features/shell/pane-drawer';
import ToolPane, { TOOLS_TAB } from '@/next/features/pane/tool-pane';
import ToolsLauncher, { type ITool } from '@/next/features/pane/tools-launcher';
import BrowserView, { idleAnnotations, type IBrowserDevtools } from '@/next/features/pane/browser-view';
import { DEV_TAB, type TDevTab } from '@/next/features/designly/devtools-data';
import { DOM_STATUS, type IDomBridge } from '@/next/features/designly/use-dom-bridge';
import { FILL_SCREEN, type IBrowserScreen } from '@/next/features/pane/browser-device';
import type { IFramePicked } from '@/next/features/pane/frame-bridge';
import { BackgroundButton } from '@/next/features/header/header-buttons';
import DesignlyHome from '@/next/features/designly/designly-home';
import ResumeDialog, { type IResumeSession } from '@/next/features/shell/resume-dialog';
import NewProjectDialog from '@/next/features/sidebar/new-project-dialog';
import Sidebar from '@/next/features/sidebar/sidebar';
import {
  CHAT_STATUS,
  SIDEBAR_VIEW,
  type IChatActions,
  type ISidebarChat,
  type ISidebarFavorites,
  type ISidebarProject,
} from '@/next/features/sidebar/types';
import '@/next/styles/tokens.css';
import '@/next/styles/motion.css';
import '@/next/styles/icons.css';
import '@/next/styles/ui.css';
import '@/next/styles/site.css';
import '@/next/styles/chat.css';
import '@/next/styles/base.css';
import '@/next/styles/icons.css';
import '@/next/styles/ui.css';
import '@/next/styles/shell.css';
import AgentTerminal from '@/next/features/terminal/agent-terminal';
import '@/next/styles/sidebar.css';
import '@/next/styles/header.css';
import '@/next/styles/tabs.css';

const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;
const ANSWER_MS = 600;
const SLOW_ANSWER_MS = 4000;

const params = new URLSearchParams(window.location.search);
const LIST = params.get('list');
const OPEN = params.get('open');
const SLOW = params.get('slow') === '1';
const TERM = params.get('term') === '1';
const FAVS = params.get('favs');
const TABS = params.get('tabs');
const PANE_TABS_MANY = params.get('paneTabs') === 'many';
const VOICE = params.get('voice');
const VOICE_FLOOR: Record<string, TFieldFloor> = {
  speak: FIELD_FLOOR.speaking,
  listen: FIELD_FLOOR.listening,
  think: FIELD_FLOOR.thinking,
};
const THEME = params.get('theme') === 'dark' ? 'dark' : 'light';
const APP_ROUTES: Record<string, TDemoKind> = { doc: 'doc', board: 'board' };
const APP_PLACES: Record<string, TDemoPlace> = { right: 'right', float: 'float', island: 'island' };
const APP_ROUTE: TDemoKind | null = APP_ROUTES[params.get('route') ?? ''] ?? null;
const APP_PLACE: TDemoPlace = APP_PLACES[params.get('place') ?? ''] ?? 'chat';
const DOT_ROUTE = params.get('route') === 'dot';
if (DOT_ROUTE) {
  // Dot's hub answers on made-up data: a morning stream with an urgent line that went to Telegram.
  const at = Date.now();
  const state = {
    paused: false,
    activeSlots: 1,
    maxSlots: 3,
    watchItems: [],
    watched: 3,
    messages: [
      {
        id: 'm1',
        userId: 'u1',
        role: 'dot',
        sourceKind: 'own',
        createdAt: at - 3 * 3600e3,
        body: 'Доброе утро. На сегодня: созвон с Сергеем в 12:00, в 19:00 теннис. Main зелёный, два MR ждут твоего ревью.',
        actions: [
          { id: 'a1', label: 'Открыть MR', primary: true },
          { id: 'a2', label: 'Позже' },
        ],
      },
      {
        id: 'm2',
        userId: 'u1',
        role: 'user',
        sourceKind: 'own',
        createdAt: at - 2 * 3600e3,
        body: 'Напомни про теннис за полчаса',
      },
      {
        id: 'm3',
        userId: 'u1',
        role: 'dot',
        sourceKind: 'own',
        createdAt: at - 2 * 3600e3 + 6e4,
        body: 'Хорошо, напомню в 18:30.',
        actions: [{ id: 'a3', label: 'На контроле', done: true, doneText: 'На контроле' }],
      },
      {
        id: 'm4',
        userId: 'u1',
        role: 'dot',
        sourceKind: 'own',
        createdAt: at - 6e5,
        telegramSentAt: at - 6e5,
        body: 'Красный main: упал web-test после f478b29. Похоже на флак e2e-smoke, перезапустить?',
        actions: [
          { id: 'a4', label: 'Перезапустить', primary: true },
          { id: 'a5', label: 'Посмотреть лог' },
        ],
      },
      {
        id: 'm5',
        userId: 'u1',
        role: 'dot',
        sourceKind: 'own',
        createdAt: at - 4e5,
        area: 'work',
        body: 'Хостинг выставил счёт на 4 200 ₽, без оплаты сервер отключат 23 декабря.\n\nОплатить счёт хостинга до 23 декабря, чтобы сервер проекта не отключили в выходные\n\n_Откуда: Почта · 16:06_',
        actions: [
          {
            id: 'next_step',
            kind: 'next_step',
            primary: true,
            label: 'Оплатить счёт хостинга до 23 декабря, чтобы сервер проекта не отключили в выходные',
            payload: 'https://pay.acme.example/1',
          },
        ],
      },
    ],
    sources: [
      { id: 's1', name: 'Telegram', label: 'личные и группы', enabled: true, broken: false },
      { id: 's2', name: 'YouTrack', label: 'задачи HRN', enabled: true, broken: false },
      { id: 's3', name: 'Grafana', label: 'алерты прода', enabled: true, broken: false },
    ],
  };
  let railData = {
    alerts: [
      {
        caseId: 'al1',
        title: 'Не входят на acme.example',
        sub: 'Прод · горит 40 мин',
        startedAt: at - 40 * 60_000,
        text: 'После выката в 18:02 вход падает с ошибкой сессии, задело около 140 человек. Метис сравнивает с прошлой версией и предложит откат или фикс.',
        cardMessageId: 'm4',
      },
      {
        caseId: 'al2',
        title: 'Возврат без аннуляции билета',
        sub: 'Деньги · 12 мин',
        startedAt: at - 12 * 60_000,
        text: 'По заказу 0c7e9b29 ушёл возврат 1 500 ₽, а билет всё ещё активен. Партнёр спрашивает в рабочем чате.',
        cardMessageId: 'm4',
      },
      {
        caseId: 'al3',
        title: 'Админку shop-admin правят по кругу',
        sub: 'Конфиг · 25 мин',
        startedAt: at - 25 * 60_000,
        text: 'За час 11 правок боевой конфигурации без автора: одно значение переключается туда и обратно.',
      },
    ],
    today: [
      {
        id: 't1',
        kind: 'ev',
        time: '09:00',
        startAt: at - 9 * 3600e3,
        title: 'Утренняя сводка',
        past: true,
        sub: '09:00 · прошла',
        text: 'Сводка за ночь готова, лежит в регулярных задачах.',
      },
      {
        id: 't3',
        kind: 'ev',
        time: '11:30',
        startAt: at - 7 * 3600e3,
        title: 'Стендап',
        past: true,
        sub: '11:30–11:45 · прошла',
        text: 'Обсудили релиз harnessly и дежурство на выходных.',
        people: [
          { name: 'Пётр', role: 'бэкенд · Acme', nick: '@petr_k' },
          { name: 'Алина', role: 'дизайн · Acme', nick: '@alina.design' },
          { name: 'Денис', role: 'инфра · Acme', nick: '@den_ops' },
          { name: 'Катя', role: 'продукт · Acme', nick: '@kate_p' },
          { name: 'Олег', role: 'поддержка · Acme', nick: '@oleg_s' },
        ],
        artifacts: [
          { title: 'Итоги стендапа', meta: '2 мин чтения', messageId: 'm1' },
          { title: 'Запись', meta: '15 мин', messageId: 'm1' },
        ],
      },
      {
        id: 't5',
        kind: 'task',
        time: '15:00',
        startAt: at - 3 * 3600e3,
        title: 'Разбор триггеров Метиса',
        past: true,
        done: true,
        sub: '15:00 · сделано',
        text: 'Причину дублей нашли, фикс в работе — HRN-1984.',
      },
      {
        id: 't7',
        kind: 'now',
        time: '18:42',
        startAt: at,
        title: 'Возврат 0c7e9b29',
        duration: '48 мин',
        sub: 'Сейчас · осталось 48 мин',
        text: 'Проверить, аннулирован ли билет, и решить, возвращать ли деньги. Успеть до встречи с JOHN в 19:30.',
        messageId: 'm4',
      },
      {
        id: 'p1',
        kind: 'par',
        startAt: at + 1,
        title: 'Влить HRN-2038',
        duration: 'ждёт CI',
        sub: 'параллельно · ждёт CI, ~6 мин',
        text: 'Сборка идёт сама — как позеленеет, останется нажать «влить».',
      },
      {
        id: 'p2',
        kind: 'par',
        startAt: at + 2,
        title: 'Ответ партнёру ЛУЧ',
        duration: 'черновик',
        sub: 'параллельно · черновик готов',
        text: 'Метис написал ответ про расхождение в выплатах. Нужно прочитать и отправить.',
        artifacts: [{ title: 'Черновик ответа', meta: '1 мин чтения', messageId: 'm1' }],
      },
      {
        id: 't8',
        kind: 'ev',
        time: '19:30',
        startAt: at + 48 * 60_000,
        title: 'Встреча с JOHN',
        sub: '19:30–20:00 · через 48 мин',
        text: 'Обсудить возврат по 0c7e9b29 и следующий шаг по интеграции Acme.',
        link: { label: 'Google Meet', provider: 'Google Meet', url: 'https://meet.google.com/abc-defg-hij' },
        people: [{ name: 'Анна', role: 'партнёр · Acme', nick: '@anna_px' }],
        artifacts: [
          { title: 'Подготовка', meta: '2 мин чтения', messageId: 'm1' },
          { title: 'Итоги 28 ноября', meta: '3 мин чтения', messageId: 'm1' },
        ],
      },
      {
        id: 't10',
        kind: 'task',
        time: '21:00',
        startAt: at + 140 * 60_000,
        title: 'Бронь зала на баскетбол',
        sub: 'До воскресенья',
        text: 'В чате «Баскетбол» 3 голоса из 4. Как наберётся четвёртый — бронировать Смольную 12.',
      },
    ],
    focus: {
      items: [
        {
          caseId: 'f1',
          title: 'Возврат 0c7e9b29',
          why: 'Проверить аннуляцию билета до 19:30',
          importance: 5,
          dueLabel: 'до 19:30',
          cardMessageId: 'm4',
          updatedAt: at,
        },
      ],
    },
  };
  const mockRoutines = {
    routines: [
      { id: 'r1', name: 'Утренняя сводка', enabled: true, next: [new Date(at + 14 * 3600e3).toISOString()] },
      { id: 'r2', name: 'Сверка выплат', enabled: true, next: [new Date(at + 15 * 3600e3).toISOString()] },
      { id: 'r3', name: 'Аналитика недели', enabled: true, next: [new Date(at + 48 * 3600e3).toISOString()] },
      {
        id: 'r4',
        name: 'Разбор возвратов',
        enabled: true,
        next: [new Date(at + 24 * 3600e3).toISOString()],
        routine: { words: 'Каждый день в 18:20' },
      },
      {
        id: 'r5',
        name: 'Дайджест партнёров',
        enabled: true,
        next: [new Date(at + 36 * 3600e3).toISOString()],
        routine: { words: 'По понедельникам в 09:00' },
      },
    ],
  };
  const mockRuns = {
    runs: [
      {
        id: 'run_live',
        ruleId: 'r4',
        status: 'running',
        summary: 'Собрал 23 возврата, сверяю с билетами',
        createdAt: new Date(at - 20 * 60_000).toISOString(),
      },
      {
        id: 'run_1',
        ruleId: 'r1',
        status: 'done',
        outcome: 'ok',
        summary: 'Подготовил сводку за ночь · 3 мин чтения',
        createdAt: new Date(at - 9 * 3600e3).toISOString(),
        finishedAt: new Date(at - 9 * 3600e3 + 60_000).toISOString(),
        result: {
          summary:
            'Ночью было тихо, кроме короткого сбоя radar-msk. Двое партнёров ответили, один ждёт договор. Выручка пятницы на 22% выше средней.',
          artifacts: [
            { title: 'Сводка за сегодня', meta: '3 мин чтения', url: 'https://docs.acme.example/demo' },
          ],
        },
      },
      {
        id: 'run_2',
        ruleId: 'r2',
        status: 'done',
        outcome: 'failed',
        summary: 'Не сходится 12 400 ₽ — три выплаты ЛУЧ',
        error: 'Три выплаты организатору ЛУЧ есть у нас, но их нет в реестре Т-Банка.',
        createdAt: new Date(at - 8 * 3600e3).toISOString(),
        finishedAt: new Date(at - 8 * 3600e3 + 60_000).toISOString(),
      },
      {
        id: 'run_3',
        ruleId: 'r3',
        status: 'done',
        outcome: 'ok',
        summary: 'Подготовил 3 документа · выручка +18%',
        createdAt: new Date(at - 26 * 3600e3).toISOString(),
        finishedAt: new Date(at - 26 * 3600e3 + 60_000).toISOString(),
        result: {
          summary:
            'Выручка +18% за неделю: рост дали два больших мероприятия в Питере, конверсия в покупку не изменилась.',
          artifacts: [
            { title: 'Выручка по дням', meta: '2 мин чтения', url: 'https://docs.acme.example/demo1' },
            { title: 'Воронка покупки', meta: '2 мин чтения', url: 'https://docs.acme.example/demo2' },
          ],
        },
      },
    ],
  };
  const jsonResp = (data: unknown) =>
    Promise.resolve(new Response(JSON.stringify(data), { headers: { 'content-type': 'application/json' } }));
  const realFetch = window.fetch.bind(window);
  window.fetch = (input, init) => {
    const u = String(input);
    if (u.includes('/api/dot/state')) return jsonResp(state);
    if (u.includes('/api/dot/read')) return Promise.resolve(new Response(null, { status: 204 }));
    if (u.includes('/api/dot/rail')) return jsonResp(railData);
    if (u.includes('/api/dot/cases/focus')) return jsonResp(railData.focus);
    if (u.includes('/api/dot/cases/') && u.includes('/attention')) {
      const m = /\/api\/dot\/cases\/([^/]+)\/attention/.exec(u);
      if (m) railData = { ...railData, alerts: railData.alerts.filter((a) => a.caseId !== m[1]) };
      return jsonResp(railData.focus);
    }
    if (u.includes('/automations/routines')) return jsonResp(mockRoutines);
    if (u.includes('/automations/runs')) return jsonResp(mockRuns);
    return realFetch(input, init);
  };
}
pinLocale(params.get('lang') === 'en' ? 'en' : 'ru');

const STRIP_TABS: readonly IStripTab[] = [
  {
    id: 'c-plan',
    title: 'Доступ к dev-машине Acme Admin',
    icon: 'message-square',
    busy: PACE.working,
    attention: false,
  },
  { id: 'c-release', title: 'Релиз 0.15.20', icon: 'message-square', busy: null, attention: false },
  {
    id: 'c-onboarding',
    title: 'Онбординг организаторов и первый платёж',
    icon: 'message-square',
    busy: null,
    attention: true,
  },
  { id: 'c-deploy', title: 'Выкат', icon: 'message-square', busy: null, attention: false },
];
const MANY_STRIP_TABS: readonly IStripTab[] = [
  ...STRIP_TABS,
  ...Array.from({ length: 8 }, (_, i) => ({
    id: `x${i}`,
    title: `Длинное название беседы номер ${i + 1}`,
    icon: 'message-square',
    busy: null,
    attention: false,
  })),
];

const PROJECTS: readonly ISidebarProject[] = [
  { id: 'p-harnessly', name: 'harnessly' },
  { id: 'p-payments', name: 'payments' },
];

/** The favorites as the machine would keep them: two groups, one chat of none; the third pinned chat is unplaced. */
/** The chats of the second machine, which come with the cluster's list on a load. */
const SECOND_MACHINE = new Set(['c-deploy', 'c-refunds-pin']);
const LOAD_REPLAY = FAVS === 'load' || FAVS === 'load-old';

// What moved in «Избранное» during a replayed load: FLIP slides (Web Animations), CSS animations by name,
// and every distinct order the favorites were drawn in.
interface IFavLoadLog {
  flip: number;
  css: Record<string, number>;
  orders: string[];
}
if (LOAD_REPLAY) {
  const log: IFavLoadLog = { flip: 0, css: {}, orders: [] };
  (window as unknown as { __favLoad: IFavLoadLog }).__favLoad = log;
  const inFavs = (el: unknown) => el instanceof Element && el.closest('.hx-favs') !== null;
  const animate = Element.prototype.animate;
  Element.prototype.animate = function (this: Element, ...args: Parameters<Element['animate']>) {
    if (inFavs(this)) log.flip += 1;
    return animate.apply(this, args);
  };
  document.addEventListener(
    'animationstart',
    (event) => {
      if (inFavs(event.target)) log.css[event.animationName] = (log.css[event.animationName] ?? 0) + 1;
    },
    true,
  );
  const watch = () => {
    const order = [...document.querySelectorAll('.hx-favs .hx-favgroup, .hx-favs [data-chat]')]
      .map((el) => (el instanceof HTMLElement && el.dataset.chat) || `[${el.getAttribute('data-drop-id')}]`)
      .join(' ');
    if (order && log.orders[log.orders.length - 1] !== order) log.orders.push(order);
    requestAnimationFrame(watch);
  };
  requestAnimationFrame(watch);
}

const SEED_FAVORITES: ISidebarFavorites = {
  groups: [
    { id: 'fg-release', name: 'Релизы', chats: ['c-release', 'c-deploy'] },
    { id: 'fg-ideas', name: 'Идеи', chats: [] },
  ],
  loose: ['c-onboarding'],
};

/** What the machine makes of «place» (the runtime's wire.Favorites.Placed), for the gallery's made-up one. */
const placed = (
  layout: ISidebarFavorites,
  id: string,
  groupId: string | null,
  beforeId: string | null,
): ISidebarFavorites => {
  const out = {
    groups: layout.groups.map((group) => ({ ...group, chats: group.chats.filter((x) => x !== id) })),
    loose: layout.loose.filter((x) => x !== id),
  };
  const target = groupId === null ? out.loose : out.groups.find((group) => group.id === groupId)?.chats;
  if (!target) return layout;
  const at = beforeId === null ? -1 : target.indexOf(beforeId);
  target.splice(at < 0 ? target.length : at, 0, id);
  return out;
};

const PANE_TOOLS: ITool[] = [
  {
    id: 'side',
    group: 'chat',
    icon: 'message-square-text',
    name: 'Боковой чат',
    hint: 'Вопрос про этот чат, агент не отвлечётся',
    kbd: '⌥⌘S',
  },
  { id: 'plan', group: 'chat', icon: 'list-checks', name: 'План', hint: 'Шаги агента и где он сейчас' },
  {
    id: 'subagents',
    group: 'chat',
    icon: 'workflow',
    name: 'Сабагенты',
    hint: 'Кого запускал агент и что он вернул',
    live: '2 работают',
  },
  { id: 'files', group: 'chat', icon: 'files', name: 'Файлы', hint: 'Папка чата: код и документы' },
  {
    id: 'terminal',
    group: 'vm',
    icon: 'square-terminal',
    name: 'Агентский терминал',
    hint: 'Что запускает агент в папке чата',
    kbd: '⌃`',
  },
  {
    id: 'shell',
    group: 'vm',
    icon: 'terminal',
    name: 'Терминал',
    hint: 'Своя оболочка на acme-runner-2 — сколько угодно вкладок',
    live: 'Открыто: 2',
  },
  { id: 'browser', group: 'vm', icon: 'globe', name: 'Браузер', hint: 'Любой адрес, дев-серверы и стенды' },
  { id: 'machine', group: 'vm', icon: 'cpu', name: 'Машина', hint: 'Нагрузка и тяжёлые процессы' },
  { id: 'designly', group: 'links', icon: 'palette', name: 'Designly', hint: 'Макеты и правки по ним' },
];
const PANE_GROUPS = [
  { id: 'chat', label: 'Этот чат' },
  { id: 'vm', label: 'Машина acme-runner-2' },
  { id: 'links', label: 'Сервисы' },
];

// A page open in a browser tab with its tools (?dev=shell&tab=site): a picked element's card, the device menu.
const SAMPLE_PAGE =
  'data:text/html;charset=utf-8,' +
  encodeURIComponent(
    '<body style="font:16px system-ui;margin:24px"><h1>Мероприятия</h1><p>Джазовый вечер, 12 ноября</p><button style="padding:10px 16px">Купить билет</button></body>',
  );

const SILENT_DOM: IDomBridge = {
  status: DOM_STATUS.silent,
  rows: [],
  selected: null,
  detail: null,
  inspect: false,
  toggle: () => {},
  select: () => {},
  hover: () => {},
  setInspect: () => {},
  reload: () => {},
};

const SiteTabSample = () => {
  const [screen, setScreen] = useState<IBrowserScreen>(FILL_SCREEN);
  const [devOpen, setDevOpen] = useState(() => new URLSearchParams(window.location.search).has('devtools'));
  const [devTab, setDevTab] = useState<TDevTab>(DEV_TAB.console);
  // DevTools under the page (&devtools): without a machine the record is empty and the tree silent.
  const devtools: IBrowserDevtools = {
    machine: 'local' as MachineId,
    slot: null,
    open: devOpen,
    onToggle: () => setDevOpen((on) => !on),
    tab: devTab,
    onTab: setDevTab,
    dom: SILENT_DOM,
    inspect: { on: false, disabled: true, onToggle: () => {} },
    onSend: () => {},
  };
  const [picked, setPicked] = useState<IFramePicked | null>({
    pick: null,
    selector: 'body > button',
    tag: 'button',
    text: 'Купить билет',
    rect: { x: 24, y: 130, width: 130, height: 40 },
    html: '<button>Купить билет</button>',
    component: null,
    url: 'https://stand-1.preview.example.com/events',
  });
  return (
    <BrowserView
      address="stand-1.preview.example.com/events"
      canBack
      canForward={false}
      src={SAMPLE_PAGE}
      error={null}
      ports={[]}
      portsError={null}
      onRetryPorts={() => {}}
      onWantPorts={() => {}}
      reloadKey={0}
      onFrame={() => {}}
      onFrameLoad={() => {}}
      signIn="none"
      onSignIn={() => {}}
      onSignInRefresh={() => {}}
      keyStep="none"
      onKeyStep={() => {}}
      onKeyStepRefresh={() => {}}
      theme="light"
      title={null}
      pins={[]}
      visits={[]}
      onPin={() => {}}
      onUnpin={() => {}}
      onGo={() => {}}
      onHistory={() => {}}
      onReload={() => {}}
      onNewTab={() => {}}
      picking={picked === null}
      onPick={() => {}}
      annotations={idleAnnotations({
        list: picked === null ? [] : [{ ...picked, id: 'a1', comment: '' }],
        editing: picked === null ? null : { id: 'a1', fresh: false },
        onCancel: () => setPicked(null),
        onCommit: () => setPicked(null),
        onRemove: () => setPicked(null),
      })}
      screen={screen}
      onScreen={setScreen}
      outsideUrl="https://stand-1.preview.example.com/events"
      devtools={devtools}
      vault={{
        entries: [
          { id: 'v1', login: 'anna@example.com', label: null },
          { id: 'v2', login: 'qa-robot', label: 'тестовый' },
        ],
        busy: false,
        onLogin: () => {},
      }}
    />
  );
};

const PANE_PORTS = [
  {
    port: 9150,
    pid: null,
    owner: null,
    command: 'python3',
    cwd: null,
    group: 'other',
    kind: 'site',
    responding: true,
    title: 'Acme Files',
    description: 'VM ↔ Mac через локальный Teleport-туннель',
    icon: null,
  },
  {
    port: 5173,
    pid: null,
    owner: null,
    command: 'node',
    cwd: null,
    group: 'chat',
    kind: 'site',
    responding: true,
    title: 'harnessly',
    description: null,
    icon: null,
  },
  {
    port: 3000,
    pid: null,
    owner: null,
    command: 'node',
    cwd: null,
    group: 'other',
    kind: 'site',
    responding: true,
    title: null,
    description: null,
    icon: null,
  },
] as const;

/** The pane's real strip, tools and new browser tab on made-up data. */
const GalleryPane = ({
  maxed,
  onToggleMax,
  onClose,
}: {
  maxed: boolean;
  onToggleMax: () => void;
  onClose: () => void;
}) => {
  const [tab, setTab] = useState(
    { browser: 'b1', site: 'b2', designly: 'd1' }[params.get('tab') ?? ''] ?? TOOLS_TAB,
  );
  const [stamp] = useState(() => Date.now());
  return (
    <ToolPane
      tabs={[
        { id: 'b1', icon: 'globe', name: 'Новая вкладка' },
        { id: 'b2', icon: 'globe', name: 'Стенд' },
        { id: 'p1', icon: 'list-checks', name: 'План' },
        { id: 'd1', icon: 'palette', name: 'Designly' },
        ...(PANE_TABS_MANY
          ? [
              { id: 'f1', icon: 'file-text', name: 'Редизайн оболочки: блоки и вкладки' },
              { id: 'f2', icon: 'sparkles', name: 'Аудит состояний интерфейса' },
              { id: 'f3', icon: 'terminal', name: 'Терминал' },
              { id: 'f4', icon: 'file-text', name: 'README.md' },
            ]
          : [
              { id: 'f1', icon: 'sparkles', name: 'Аудит состояний' },
              { id: 'f2', icon: 'file-text', name: 'План выката' },
            ]),
      ]}
      tab={tab}
      maxed={maxed}
      strip={
        <BackgroundButton
          background={{ running: 2, total: 3, recap: false, open: false, onToggle: () => {} }}
        />
      }
      onPick={setTab}
      onCloseTab={() => {}}
      onToggleMax={onToggleMax}
      onClose={onClose}
    >
      {tab === TOOLS_TAB && (
        <ToolsLauncher tools={PANE_TOOLS} groups={PANE_GROUPS} onOpen={() => {}} onAddress={() => {}} />
      )}
      {tab === 'd1' && (
        <DesignlyHome
          cards={[
            {
              id: 'a',
              title: 'Ссылки рассылки',
              boards: 3,
              updatedAt: stamp - 3_600_000,
              image: null,
              kind: 'site',
              pinned: true,
              drawing: false,
              owner: null,
            },
            {
              id: 'b',
              title: 'Питч-дек',
              boards: 8,
              updatedAt: stamp - 86_400_000,
              image: null,
              kind: 'slides',
              pinned: false,
              drawing: true,
              owner: null,
            },
          ]}
          error={null}
          now={stamp}
          onPin={() => Promise.resolve()}
          onOpen={() => {}}
          onRetry={() => {}}
          compose={null}
        />
      )}
      {tab === 'b2' && <SiteTabSample />}
      {tab === 'b1' && (
        <BrowserView
          address=""
          canBack={false}
          canForward={false}
          src={null}
          error={null}
          ports={PANE_PORTS.map((p) => ({ ...p }))}
          portsError={null}
          onRetryPorts={() => {}}
          reloadKey={0}
          onFrame={() => {}}
          onFrameLoad={() => {}}
          signIn="none"
          onSignIn={() => {}}
          onSignInRefresh={() => {}}
          keyStep="none"
          onKeyStep={() => {}}
          onKeyStepRefresh={() => {}}
          theme="light"
          title={null}
          pins={[{ text: 'admin.example.com', name: 'Admin (test)' }]}
          visits={[]}
          onPin={() => {}}
          onUnpin={() => {}}
          onWantPorts={() => {}}
          onGo={() => {}}
          onHistory={() => {}}
          onReload={() => {}}
          onNewTab={() => {}}
          picking={false}
          onPick={() => {}}
          annotations={idleAnnotations()}
          screen={FILL_SCREEN}
          onScreen={() => {}}
          outsideUrl={null}
          devtools={null}
          vault={null}
        />
      )}
    </ToolPane>
  );
};

const FEED_TEXT = Array.from(
  { length: 24 },
  (_, i) =>
    `Абзац ${i + 1}. Агент разобрал задачу, прошёл по файлам панели, поправил анимацию и проверил, что лента остаётся на месте, пока колонка чата меняет ширину вместе с правой панелью.`,
);

/** What the runtime's message search would find in the made-up chats: the words are matched here, the way it does. */
const seedMessages = (now: number): readonly MessageHit[] => {
  const hit = (
    chat: string,
    n: number,
    ago: number,
    role: MessageHit['role'],
    snippet: string,
  ): MessageHit => ({
    convId: chat as MessageHit['convId'],
    entryId: `c:00000000-0000-4000-8000-00000000000${n}#0`,
    turnId: `c:00000000-0000-4000-8000-00000000000${n}#0`,
    at: now - ago,
    role,
    snippet,
  });
  return [
    hit(
      'c-deploy',
      1,
      70 * MIN,
      'user',
      '…выкат на прод упал на миграции, посмотри логи джобы и скажи, что делать…',
    ),
    hit(
      'c-deploy',
      2,
      66 * MIN,
      'agent',
      'Миграция упала на дубле индекса: откатил её и выкатил заново, прод жив.',
    ),
    hit(
      'c-onboarding',
      3,
      5 * DAY,
      'agent',
      'Для платежей нужна миграция схемы: добавим таблицу выплат и индекс по организатору.',
    ),
    hit(
      'c-refunds',
      4,
      2 * HOUR,
      'user',
      'Сверь акт по возвратам за октябрь и найди расхождения по миграции платежей',
    ),
  ];
};

const seedChats = (now: number): ISidebarChat[] => {
  const chat = (id: string, title: string, ago: number, extra: Partial<ISidebarChat> = {}): ISidebarChat => ({
    id,
    title,
    status: CHAT_STATUS.none,
    pinned: false,
    projectId: null,
    createdAt: now - ago,
    lastPromptAt: now - ago,
    lastActivityAt: now - ago,
    terminal: true,
    canStopTerminal: true,
    ...extra,
  });
  return [
    chat('c-release', 'Чеклист релиза 1.80', 3 * DAY, { pinned: FAVS !== 'none', terminal: false }),
    chat('c-onboarding', 'Онбординг в payments', 5 * DAY, { pinned: FAVS !== 'none' }),
    chat('c-sidebar', 'Сайдбар нового интерфейса', 2 * MIN, {
      status: CHAT_STATUS.thinking,
      projectId: 'p-harnessly',
    }),
    chat('c-queue', 'Очередь сообщений v2', 40 * MIN, {
      status: CHAT_STATUS.question,
      projectId: 'p-harnessly',
    }),
    chat('c-refunds', 'Возвраты: акт сверки', 2 * HOUR, {
      status: CHAT_STATUS.perm,
      projectId: 'p-payments',
    }),
    chat('c-l1', 'Форма оплаты с проверкой карты', 20 * MIN, {
      status: CHAT_STATUS.thinking,
      launch: { id: 'l1', prompt: 'Форма оплаты с проверкой карты', model: 'Opus 5.5' },
    }),
    chat('c-l2', 'Форма оплаты с проверкой карты', 20 * MIN, {
      status: CHAT_STATUS.done,
      launch: { id: 'l1', prompt: 'Форма оплаты с проверкой карты', model: 'Sonnet 5.5' },
    }),
    chat('c-plan', 'План миграции на сторы', 12 * MIN, { status: CHAT_STATUS.plan }),
    chat('c-bg', 'Прогон тестов в фоне', 8 * MIN, {
      status: CHAT_STATUS.background,
      waitsFor: 'Ждёт: 2 сабагента, команда npm test, пробуждение в 12:30',
      projectId: 'p-harnessly',
    }),
    chat('c-sidebar-review', 'Ревью диффа сайдбара', MIN, {
      status: CHAT_STATUS.thinking,
      projectId: 'p-harnessly',
      parentId: 'c-sidebar',
    }),
    chat('c-sidebar-tests', 'Прогон тестов сайдбара', 90 * 1000, {
      status: CHAT_STATUS.done,
      projectId: 'p-harnessly',
      parentId: 'c-sidebar',
    }),
    // Past the folder's first five: «Дальше» under them.
    chat('c-hub', 'Хаб: вход по ссылке', 3 * HOUR, { projectId: 'p-harnessly' }),
    chat('c-voice', 'Голос в поле', 5 * HOUR, { projectId: 'p-harnessly' }),
    chat('c-pane', 'Правая панель: вкладки', DAY, { projectId: 'p-harnessly' }),
    chat('c-oss', 'Экспорт на GitHub', 2 * DAY, { projectId: 'p-harnessly' }),
    chat('c-images', 'Пропажа картинок S3', 25 * MIN, { status: CHAT_STATUS.done }),
    chat('c-images-logs', 'Логи S3 за неделю', 20 * MIN, { status: CHAT_STATUS.done, parentId: 'c-images' }),
    chat('c-deploy', 'Выкат на прод упал на миграции', 70 * MIN, {
      status: CHAT_STATUS.failed,
      pinned: FAVS !== 'none',
    }),
    chat('c-refunds-pin', 'Возвраты: заявка и документы', 6 * HOUR, { pinned: FAVS !== 'none' }),
    chat('c-stopped', 'Прогон Playwright по галерее', 3 * HOUR, { status: CHAT_STATUS.stopped }),
    chat('c-machine', 'Сборка образа runner-2', 4 * HOUR, { status: CHAT_STATUS.waitingMachine }),
    chat('c-limit', 'Сверка платежей за сентябрь', 90 * MIN, {
      status: CHAT_STATUS.limited,
      waitsFor: 'Ждёт сброса лимита до 18:00',
    }),
    // Chats an app started for the person: its folder, until the person drags one out.
    chat('c-app-retry', 'Повторы оплаты падают на таймауте', 20 * MIN, {
      status: CHAT_STATUS.done,
      from: { app: 'inbox', label: 'Входящие' },
    }),
    chat('c-app-review', 'Ревью: вход по ссылке', 2 * HOUR, { from: { app: 'inbox', label: 'Входящие' } }),
    chat('c-copy', 'Тексты экрана оплаты', 26 * HOUR),
    chat('c-posthog', 'PostHog: дашборд оплаты', 30 * HOUR),
    chat('c-angular', 'Angular 22: линт и API', 3 * DAY),
    chat('c-scanner', 'Сканер: офлайн-режим двери', 12 * DAY),
  ];
};

const GB = 1024 ** 3;
const BOOTED = Date.now();

/** The machine's load and its verdict per state of `&health`, the way the runtime sends them. */
const HEALTH_STATES = {
  ok: {
    load: { cpu: 0.38, memUsed: 12.4 * GB, memTotal: 32 * GB, diskFree: 120 * GB, diskTotal: 260 * GB },
    issues: [],
    other: [],
  },
  warn: {
    load: { cpu: 0.42, memUsed: 19.6 * GB, memTotal: 32 * GB, diskFree: 21 * GB, diskTotal: 260 * GB },
    issues: [{ metric: 'disk', level: 'warn' }],
    other: [{ metric: 'mem', level: 'warn' }],
  },
  critical: {
    load: { cpu: 0.96, memUsed: 28.9 * GB, memTotal: 32 * GB, diskFree: 2.6 * GB, diskTotal: 260 * GB },
    issues: [
      { metric: 'disk', level: 'critical' },
      { metric: 'mem', level: 'warn' },
      { metric: 'cpu', level: 'warn' },
    ],
    other: [{ metric: 'mem', level: 'critical' }],
  },
} as const satisfies Record<
  HealthLevel,
  {
    load: Omit<MachineLoad, 'at' | 'busyAgents'>;
    issues: readonly HealthIssue[];
    other: readonly HealthIssue[];
  }
>;
const HEALTH_PARAM = params.get('health');
const HEALTH: HealthLevel = HEALTH_PARAM === 'ok' || HEALTH_PARAM === 'critical' ? HEALTH_PARAM : 'warn';
const levelOf = (issues: readonly HealthIssue[]): HealthLevel => issues[0]?.level ?? 'ok';

const viewOf = (
  id: string,
  name: string,
  issues: readonly HealthIssue[],
  load?: Omit<MachineLoad, 'at' | 'busyAgents'>,
  reach: MachineView['machine']['reach'] = 'online',
): MachineView => ({
  machine: {
    id,
    name,
    host: `${id}.machines.example.com`,
    reach,
    lastSeenAt: BOOTED,
    runtime: { version: '1.82.0', proto: 2, features: [] },
    agents: [
      {
        provider: 'claude',
        version: '2.3.1',
        status: 'ready',
        models: [],
        canSwitchModel: true,
      },
    ],
    ...(load ? { load: { ...load, at: BOOTED, busyAgents: 3 } } : {}),
    health: { level: levelOf(issues), since: BOOTED - 4 * MIN, issues: [...issues] },
  },
  runtime: 'v2',
  epoch: null,
  features: [],
  limits: null,
});

const STATE = HEALTH_STATES[HEALTH];
const MACHINE_VIEW = viewOf('runner-2', 'Моя ВМ', STATE.issues, STATE.load);
const OTHER_VIEWS = [
  viewOf('dev-department', 'Ромина ВМ', STATE.other),
  viewOf('macbook', 'MacBook', [], undefined, 'unreachable'),
];
const MACHINE = cardOf(MACHINE_VIEW, false);
const OTHERS = OTHER_VIEWS.map(choiceOf);
const MACHINE_NOTICES = [MACHINE_VIEW, ...OTHER_VIEWS].flatMap(({ machine }) => {
  const alert = alertOf(machine, false);
  return alert && machine.health
    ? [{ id: machine.id, name: machine.name, alert, since: machine.health.since, urgent: true }]
    : [];
});

const sessionsOf = (now: number): IResumeSession[] => [
  {
    id: 's1',
    provider: 'claude',
    first: 'Почини падение e2e на очереди',
    last: 'Готово: тест зелёный, причина — гонка в outbox',
    dir: '~/workspace/harnessly',
    branch: 'abc-3143-delivery',
    machine: 'Моя ВМ',
    at: now - 20 * MIN,
    off: false,
  },
  {
    id: 's2',
    provider: 'codex',
    first: 'Разбери отчёт Т-Банка за сентябрь',
    last: 'Сверил 1 204 строки, расхождений 3',
    dir: '~/workspace/payments',
    branch: null,
    machine: 'Ромина ВМ',
    at: now - 5 * HOUR,
    off: false,
  },
  {
    id: 's3',
    provider: 'claude',
    first: 'Свёрстай карточку мероприятия',
    last: 'Жду ответа: какой вариант обложки',
    dir: '~/workspace/storefront',
    branch: 'feat/event-card',
    machine: 'MacBook',
    at: now - 2 * DAY,
    off: true,
  },
];

/** The list as `&list=` asks: loading and failed are null, empty is []. */
const listOf = (chats: readonly ISidebarChat[]): readonly ISidebarChat[] | null => {
  if (LIST === 'loading' || LIST === 'error') return null;
  if (LIST === 'empty') return [];
  return chats;
};

/** An answer after a pause; the ids in `failOnce` fail the first time. */
const answer = (failOnce: Set<string>, key: string) =>
  new Promise<void>((resolve, reject) =>
    setTimeout(
      () => {
        if (failOnce.has(key)) {
          failOnce.delete(key);
          reject(new Error('Сервер ответил 503'));
        } else resolve();
      },
      SLOW ? SLOW_ANSWER_MS : ANSWER_MS,
    ),
  );

const Gallery = () => {
  const [now] = useState(() => Date.now());
  const [chats, setChats] = useState<ISidebarChat[]>(() =>
    LOAD_REPLAY ? seedChats(now).filter((c) => !SECOND_MACHINE.has(c.id)) : seedChats(now),
  );
  const [projects, setProjects] = useState<readonly ISidebarProject[]>(PROJECTS);
  // The strip keeps its own order, as the tabs store does: a carried tab stays where it is put.
  const [stripTabs, setStripTabs] = useState<readonly IStripTab[]>(
    TABS === 'many' ? MANY_STRIP_TABS : STRIP_TABS,
  );
  const [favorites, setFavorites] = useState<ISidebarFavorites>(
    FAVS === 'none' || LOAD_REPLAY ? { groups: [], loose: [] } : SEED_FAVORITES,
  );
  // The replayed load: the layout is unknown (null) until the cluster's list and the person's layout came.
  const [layoutWait, setLayoutWait] = useState(FAVS === 'load');
  useEffect(() => {
    if (!LOAD_REPLAY) return;
    const steps: [number, () => void][] = [
      // m1's own list with its layout: two of its pinned chats, ungrouped.
      [400, () => setFavorites({ groups: [], loose: ['c-onboarding', 'c-release'] })],
      // The cluster's list (the second machine's chats) and the person's layout.
      [
        900,
        () => {
          setChats(seedChats(now));
          setFavorites(SEED_FAVORITES);
          setLayoutWait(false);
        },
      ],
      // The second machine's own list: new records of the same chats.
      [1600, () => setChats(seedChats(now).map((c) => ({ ...c, lastActivityAt: c.lastActivityAt + 1 })))],
      // The next beat: the same layout anew.
      [2400, () => setFavorites({ ...SEED_FAVORITES })],
    ];
    const timers = steps.map(([at, step]) => setTimeout(step, at));
    return () => timers.forEach(clearTimeout);
  }, [now]);
  const [currentId, setCurrentId] = useState<string | null>(
    params.get('route') === 'home' ? null : 'c-sidebar',
  );
  const [rail, setRail] = useState(params.get('rail') === '1');
  const [drawerOpen, setDrawerOpen] = useState(OPEN === 'drawer');
  const [notif, setNotif] = useState<{ anchor: HTMLElement | null; side: 'right' | 'bottom' } | null>(null);
  const [searchOpen, setSearchOpen] = useState(OPEN === 'search');
  const [query, setQuery] = useState('');
  const [scope, setScope] = useState('all');
  const [newProject, setNewProject] = useState(OPEN === 'newproject');
  const [resume, setResume] = useState(OPEN === 'resume');
  const [pane, setPane] = useState(OPEN === 'pane' || params.get('max') === '1');
  const [paneMax, setPaneMax] = useState(params.get('max') === '1');
  const [background, setBackground] = useState(false);
  const [failOnce] = useState(() => new Set(['delete:c-copy', 'pin:c-angular']));

  useEffect(() => {
    // The centre opens from «Уведомления» once the sidebar is on screen.
    const frame = requestAnimationFrame(() => {
      if (OPEN === 'notif')
        setNotif({
          anchor: document.querySelectorAll<HTMLElement>('.hx-nav__item')[3] ?? null,
          side: 'right',
        });
    });
    if (OPEN === 'toast') {
      toast('Ссылка скопирована', { tone: 'success' });
      toast('Не удалось закрепить чат', {
        tone: 'error',
        description: 'Сервер ответил 503',
        action: { label: 'Повторить', onClick: () => {} },
      });
    }
    return () => cancelAnimationFrame(frame);
  }, []);

  // A new chat comes in a moment after load: it slides into «Сегодня».
  useEffect(() => {
    const timer = setTimeout(
      () =>
        setChats((current) => [
          {
            id: 'c-fresh',
            title: 'Новый: разбор лагов шторки',
            status: CHAT_STATUS.thinking,
            pinned: false,
            projectId: null,
            createdAt: Date.now(),
            lastPromptAt: Date.now(),
            lastActivityAt: Date.now(),
            terminal: true,
            canStopTerminal: true,
          },
          ...current,
        ]),
      2500,
    );
    return () => clearTimeout(timer);
  }, []);

  const patch = useCallback(
    (id: string, change: Partial<ISidebarChat>) =>
      setChats((current) => current.map((chat) => (chat.id === id ? { ...chat, ...change } : chat))),
    [],
  );

  const actions = useMemo<IChatActions>(
    () => ({
      onRename: (id, title) => answer(failOnce, `rename:${id}`).then(() => patch(id, { title })),
      onPin: (id, pinned) => answer(failOnce, `pin:${id}`).then(() => patch(id, { pinned })),
      onMove: (id, projectId) => answer(failOnce, `move:${id}`).then(() => patch(id, { projectId })),
      onDelete: (id) =>
        answer(failOnce, `delete:${id}`).then(() =>
          setChats((current) => current.filter((chat) => chat.id !== id)),
        ),
      onPlaceFavorite: (id, groupId, beforeId) =>
        answer(failOnce, `place:${id}`).then(() => {
          patch(id, { pinned: true });
          setFavorites((current) => placed(current, id, groupId, beforeId));
        }),
      onCreateGroup: (name) =>
        answer(failOnce, 'group:new').then(() => {
          const id = `fg-${name.toLowerCase().replace(/\s+/g, '-')}-${Date.now()}`;
          setFavorites((current) => ({ ...current, groups: [...current.groups, { id, name, chats: [] }] }));
          return id;
        }),
      onRenameGroup: (id, name) =>
        answer(failOnce, `group:${id}`).then(() =>
          setFavorites((current) => ({
            ...current,
            groups: current.groups.map((group) => (group.id === id ? { ...group, name } : group)),
          })),
        ),
      onDeleteGroup: (id) =>
        answer(failOnce, `group:${id}`).then(() =>
          setFavorites((current) => {
            const gone = current.groups.find((group) => group.id === id);
            return {
              groups: current.groups.filter((group) => group.id !== id),
              loose: [...(gone?.chats ?? []), ...current.loose],
            };
          }),
        ),
      onMoveGroup: (id, beforeId) =>
        answer(failOnce, `group:${id}`).then(() =>
          setFavorites((current) => {
            const group = current.groups.find((item) => item.id === id);
            if (!group) return current;
            const rest = current.groups.filter((item) => item.id !== id);
            const at = rest.findIndex((item) => item.id === beforeId);
            rest.splice(at < 0 ? rest.length : at, 0, group);
            return { ...current, groups: rest };
          }),
        ),
      onNewChatIn: (projectId) => {
        setCurrentId(null);
        void toast(`Новый чат в проекте ${projects.find((p) => p.id === projectId)?.name ?? ''}`, {
          tone: 'info',
        });
      },
      onCopyLink: () =>
        answer(failOnce, 'copy').then(() => void toast('Ссылка скопирована', { tone: 'success' })),
      onTerminal: () => toast('Терминал агента откроется в панели', { tone: 'info' }),
      onNewProject: () => setNewProject(true),
    }),
    [failOnce, patch, projects],
  );

  const listChats = listOf(chats);
  const chat = chats.find((item) => item.id === currentId) ?? null;
  const parentChat = chats.find((item) => item.id === chat?.parentId) ?? null;
  const fromChats = notificationsFromChats(listChats);
  const notifications: readonly INotification[] | null = fromChats && [
    ...notificationsFromMachines(MACHINE_NOTICES),
    ...fromChats,
  ];
  const [machineReveal, setMachineReveal] = useState(0);
  useEffect(() => {
    const root = document.documentElement;
    root.dataset.theme = THEME;
    root.classList.toggle('dark', THEME === 'dark');
    root.style.colorScheme = THEME;
  }, []);

  const sidebar = (
    <Sidebar
      brand="harnessly"
      hubHref="https://hub.example.com/"
      chats={listChats}
      projects={LIST === 'empty' ? [] : projects}
      favorites={layoutWait ? null : favorites}
      loadError={LIST === 'error' ? 'Чаты не загрузились: машина не отвечает' : null}
      onRetryLoad={() => void toast('Пробуем ещё раз', { tone: 'info' })}
      currentId={currentId}
      view={SIDEBAR_VIEW.chat}
      now={now}
      person={{ name: 'Пётр' }}
      machine={MACHINE}
      otherMachines={OTHERS}
      machineReveal={machineReveal}
      unread={(notifications ?? []).length > 0}
      notificationsOpen={notif !== null}
      searchOpen={searchOpen}
      more={[
        { id: 'apps', icon: 'app-window', label: 'Приложения', current: false, onSelect: () => {} },
        { id: 'efficiency', icon: 'gauge', label: 'Эффективность', current: false, onSelect: () => {} },
        { id: 'stats', icon: 'chart-column', label: 'Статистика', current: false, onSelect: () => {} },
      ]}
      profile={[
        { id: 'settings', icon: 'settings-2', label: 'Настройки', current: false, onSelect: () => {} },
        {
          id: 'legacy',
          icon: 'undo-2',
          label: 'Вернуться в старый интерфейс',
          current: false,
          onSelect: () => {},
        },
      ]}
      actions={actions}
      dot={DOT_ROUTE ? { current: true, onOpen: () => {} } : undefined}
      onOpen={(id) => {
        setCurrentId(id);
        setDrawerOpen(false);
      }}
      onNewChat={() => {
        setCurrentId(null);
        setDrawerOpen(false);
      }}
      onSearch={() => {
        setDrawerOpen(false);
        setSearchOpen(true);
      }}
      onDesignly={() => toast('Designly — отдельная фича', { tone: 'info' })}
      designs={{
        rows: [
          { id: 'ostrovok', title: 'Досье отеля — хакатон Островка', kind: 'site' },
          { id: 'q3', title: 'Три месяца, которые изменили Acme', kind: 'slides' },
          { id: 'promo', title: 'Ролик к запуску', kind: 'video' },
          { id: 'admin', title: 'Acme Admin — страницы', kind: 'site' },
          { id: 'ds', title: 'Acme DS', kind: 'ds' },
          { id: 'pitch', title: 'Питч-дек', kind: 'slides' },
          { id: 'landing', title: 'Лендинг организатора', kind: 'site' },
        ],
        current: null,
        onOpen: (id) => toast(`Открыть дизайн ${id}`, { tone: 'info' }),
      }}
      onNotifications={(anchor) => setNotif((current) => (current ? null : { anchor, side: 'right' }))}
      onToggleRail={() => setRail((current) => !current)}
      onCloseDrawer={() => setDrawerOpen(false)}
      onPickMachine={(id) => answer(failOnce, `machine:${id}`)}
      onManageMachines={() => {}}
    />
  );

  return (
    <AppFrame
      rail={rail}
      drawerOpen={drawerOpen}
      onDrawerChange={setDrawerOpen}
      sidebar={sidebar}
      aside={
        currentId !== null ? (
          <PaneDrawer open={pane} onClose={() => setPane(false)} wide={paneMax}>
            <GalleryPane
              maxed={paneMax}
              onToggleMax={() => setPaneMax((m) => !m)}
              onClose={() => setPane(false)}
            />
          </PaneDrawer>
        ) : null
      }
      tabs={
        TABS ? (
          <TabStrip
            tabs={stripTabs}
            active={currentId ?? 'c-plan'}
            onActivate={setCurrentId}
            onClose={() => {}}
            onNew={() => setCurrentId(null)}
            onMove={(id, index) =>
              setStripTabs((current) => {
                const tab = current.find((item) => item.id === id);
                if (!tab) return current;
                const rest = current.filter((item) => item.id !== id);
                return [...rest.slice(0, index), tab, ...rest.slice(index)];
              })
            }
            onCloseOthers={() => {}}
            onCloseRight={() => {}}
          />
        ) : undefined
      }
      overlays={
        <>
          <ToastHost />
          <NotificationCenter
            open={notif !== null}
            anchor={notif?.anchor ?? null}
            side={notif?.side ?? 'right'}
            items={notifications}
            now={now}
            onClose={() => setNotif(null)}
            onOpenItem={(item) => {
              setNotif(null);
              if (item.chatId) setCurrentId(item.chatId);
              else setMachineReveal((n) => n + 1);
            }}
            onReadAll={() => answer(failOnce, 'read-all')}
          />
          <SearchDialog
            open={searchOpen}
            onClose={() => setSearchOpen(false)}
            query={query}
            onQuery={setQuery}
            scopes={CHAT_SCOPES}
            scope={scope}
            onScope={setScope}
            results={[
              ...searchChats(chats, query, undefined, now),
              ...messageGroups(
                query.trim().length < 2
                  ? []
                  : seedMessages(now).filter((hit) =>
                      foldText(query)
                        .split(/\s+/)
                        .filter(Boolean)
                        .every((word) => foldText(hit.snippet).includes(word)),
                    ),
                chats,
                now,
              ),
            ]}
            recent={recentChats(chats, false, now)}
            onPick={(row) => {
              setSearchOpen(false);
              setCurrentId(row.id);
            }}
          />
          <NewProjectDialog
            open={newProject}
            onClose={() => setNewProject(false)}
            onCreate={(name) =>
              answer(failOnce, `project:${name}`).then(() =>
                setProjects((current) => [...current, { id: `p-${current.length + 1}`, name }]),
              )
            }
          />
          <ResumeDialog
            open={resume}
            onClose={() => setResume(false)}
            sessions={sessionsOf(now)}
            now={now}
            onResume={(id) => answer(failOnce, `resume:${id}`)}
          />
        </>
      }
    >
      {APP_ROUTE && (
        <AppStageDemo
          kind={APP_ROUTE}
          place={APP_PLACE}
          onOpenDrawer={() => setDrawerOpen(true)}
          toolPane={{ open: pane, onToggle: () => setPane((current) => !current) }}
        />
      )}
      {DOT_ROUTE && <DotPage onOpenDrawer={() => setDrawerOpen(true)} />}
      {!APP_ROUTE && !DOT_ROUTE && (
        <ChatHeader
          chat={chat}
          parent={parentChat && { title: parentChat.title, onOpen: () => setCurrentId(parentChat.id) }}
          projects={projects}
          actions={actions}
          machine={{ card: MACHINE, others: OTHERS }}
          drawerOpen={drawerOpen}
          onOpenDrawer={() => setDrawerOpen(true)}
          onNewChat={() => setCurrentId(null)}
          terminal={null}
          pane={{ open: pane, onToggle: () => setPane((current) => !current) }}
          background={{
            running: background ? 0 : 2,
            total: 3,
            recap: false,
            open: background,
            onToggle: () => setBackground((current) => !current),
          }}
          bell={{
            unread: (notifications ?? []).length > 0,
            open: notif !== null,
            onToggle: (anchor) => setNotif((current) => (current ? null : { anchor, side: 'bottom' })),
          }}
        />
      )}
      {!APP_ROUTE && !DOT_ROUTE && currentId === null && (
        <Greeting name="Пётр" onResume={() => setResume(true)} />
      )}
      {!APP_ROUTE && !DOT_ROUTE && currentId !== null && (
        <ChatStage key={currentId} paneOpen={pane}>
          {chat?.status === CHAT_STATUS.thinking ? null : (
            <div className="hx-chat">
              <div className="hx-feed">
                <div className="hx-feed__inner">
                  {FEED_TEXT.map((text) => (
                    <p key={text}>{text}</p>
                  ))}
                </div>
              </div>
            </div>
          )}
        </ChatStage>
      )}
      <GalleryVoice titleOf={(id) => chats.find((c) => c.id === id)?.title ?? null} onBack={setCurrentId} />
      {currentId !== null && TERM && (
        <AgentTerminal
          open
          url="ws://127.0.0.1:9/terminal"
          cwd="/home/coder/workspace/harnessly"
          title={chat?.title ?? ''}
          provider="claude"
          onClose={() => undefined}
        />
      )}
    </AppFrame>
  );
};

const VoiceBar = lazy(() => import('@/next/features/voice-live/voice-bar'));

/** A talk emulated without a call: the field's state, as the voice publishes it. */
const GalleryVoice = ({
  titleOf,
  onBack,
}: {
  titleOf: (id: string) => string | null;
  onBack: (id: string) => void;
}) => {
  useEffect(() => {
    const floor = VOICE ? VOICE_FLOOR[VOICE] : undefined;
    if (!floor) return;
    setVoiceField({
      host: null,
      conv: 'c-queue' as ConvId,
      machine: 'gallery' as MachineId,
      end: () => setVoiceField(null),
      floor,
      level: () => 0.6,
      heard: '',
      said: '',
      typed: () => undefined,
      head: params.get('head') === 'face' ? 'face' : 'h',
      interrupted: false,
      muted: false,
      mute: () => undefined,
    });
    setVoiceExpanded(false);
    return () => setVoiceField(null);
  }, []);
  return (
    <Suspense fallback={null}>
      <VoiceBar titleOf={(id) => titleOf(id)} onBack={(id) => onBack(id)} at="gallery" />
    </Suspense>
  );
};

const ShellGallery = () => <Gallery />;

export default ShellGallery;
