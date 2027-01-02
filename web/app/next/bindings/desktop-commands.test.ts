// @vitest-environment jsdom
import { beforeEach, expect, it, vi } from 'vitest';
import { controlCommand, uniqueTitle } from './control-words';
import { offerControlBoard } from './control-target';
import type { ConvId, MachineId } from '@/next/protocol/v2';

const f = vi.hoisted(() => ({
  path: '/c/tab-c1',
  call: vi.fn(),
  go: vi.fn(),
  send: vi.fn(),
  pane: vi.fn(),
  queue: vi.fn(),
  shell: vi.fn(),
  edit: vi.fn(),
  undo: vi.fn(),
  queueGuest: vi.fn(),
  chats: [
    { id: 'tab-c1', title: 'Афиша', machineId: 'm1' },
    { id: 'tab-c2', title: 'Платежи', machineId: 'm2' },
  ],
}));
vi.mock('@/next/lib/native/native', () => ({ nativeShellNow: () => ({ has: () => true, call: f.call }) }));
vi.mock('@/platform/router', () => ({
  default: {
    get asPath() {
      return f.path;
    },
  },
}));
vi.mock('@/next/routes/routes', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/next/routes/routes')>()),
  goTo: f.go,
}));
vi.mock('@/next/stores/conversations', () => ({
  conversationsByActivity: () => f.chats,
  conversationsStore: { get: (id: string) => f.chats.find((x) => x.id === id) },
}));
vi.mock('@/next/stores/pane-state', () => ({
  chatPanes: { update: f.pane, queue: f.queue },
  chatPaneOf: () => ({ open: true, active: 'shell:1', tabs: [{ kind: 'shell', id: 'shell:1' }] }),
}));
vi.mock('./pane-shell', () => ({ openPaneShell: f.shell, canOpenTerminal: () => true }));
vi.mock('./shell-model', () => ({ terminalRuns: () => true }));
vi.mock('@/next/stores/chat-state', () => ({ sendModeNow: () => 'send' }));
vi.mock('@/next/commands', () => ({ sendMessage: f.send }));
vi.mock('./control-guest-browser', () => ({ queueGuestBrowser: f.queueGuest }));
vi.mock('@/next/features/voice-live/api', () => ({ quickEdit: f.edit, undoQuickEdit: f.undo }));
vi.mock('@/next/features/designly/api', () => ({
  fetchLibrary: async () => ({
    designs: [
      { id: 'demo', title: 'Продажи', boards: [{ title: 'Сеансы', path: 'seats.board' }] },
      { id: 'read', title: 'Закрытый', role: 'view', boards: [] },
    ],
  }),
}));
import { captureVoiceControl, desktopWords, linkControl } from './desktop-commands';

const m = 'm1' as MachineId;
const run = (s: string) => desktopWords(s, m);
beforeEach(() => {
  vi.clearAllMocks();
  linkControl(null);
  f.path = '/c/tab-c1';
  f.call.mockResolvedValue(true);
});
it('uses only an already enabled guest in the spoken task’s exact chat', async () => {
  expect(controlCommand('in the guest browser show the listing')).toEqual({
    kind: 'guest-browser',
    words: 'show the listing',
  });
  const task = 'Привет, Харнесли, в чистом браузере найди афишу';
  f.call.mockResolvedValueOnce(null);
  expect(await run(task)).toContain('Запустите');
  expect(f.queueGuest).not.toHaveBeenCalled();
  f.call.mockResolvedValueOnce({ device: 'dv_123abc', origin: 'https://example.com' });
  f.queueGuest.mockResolvedValueOnce(true);
  expect(await run(task)).toContain('в очереди');
  expect(f.queueGuest).toHaveBeenCalledWith(
    'tab-c1',
    'm1',
    expect.objectContaining({ text: 'найди афишу', action: 'guest', device: 'dv_123abc' }),
  );
  f.call.mockImplementationOnce(async () => {
    f.path = '/c/tab-c2';
    return { device: 'dv_123abc', origin: 'https://example.com' };
  });
  expect(await run(task)).toContain('Запустите');
  expect(f.queueGuest).toHaveBeenCalledTimes(1);
  expect(f.send).not.toHaveBeenCalled();
});
it('keeps task words, refuses credentials in an address and does not choose between duplicate names', () => {
  expect(controlCommand('Привет, Harnessly, открой сайт https://example.com/A?q=One')).toEqual({
    kind: 'browser',
    url: 'https://example.com/A?q=One',
  });
  expect(controlCommand('открой сайт https://user@example.com/')).toBeNull();
  expect(controlCommand('открой сайт javascript:alert(1)')).toBeNull();
  expect(controlCommand('открой чат Афиша и нажми кнопку')).toBeNull();
  expect(uniqueTitle([{ title: 'План работы' }, { title: 'План продаж' }], 'план')).toBeUndefined();
  expect(uniqueTitle([{ title: 'Работа' }, { title: 'Работа' }], 'работа')).toBeUndefined();
});
it('opens a second window without replacing the current conversation and follows focus in the original one', async () => {
  await run('Открой чат Платежи в отдельном окне');
  expect(f.call).toHaveBeenCalledWith('desktop.call', { op: 'chat.window', args: { chat: 'tab-c2' } });
  expect(f.go).not.toHaveBeenCalled();
  const focus = vi.fn();
  await desktopWords('Перейди в чат Платежи', m, focus);
  expect(focus).toHaveBeenCalledWith('tab-c2');
  expect(f.go).toHaveBeenCalledWith({ kind: 'chat', id: 'tab-c2' });
  expect(f.send).not.toHaveBeenCalled();
});
it.each([
  ['Открой терминал агента', 'terminal'],
  ['Покажи файлы проекта', 'files'],
  ['Покажи изменения', 'legacy'],
  ['Покажи сабчаты', 'subagent'],
  ['Show artifacts', 'legacy'],
  ['Открой план', 'plan'],
  ['Открой правую панель', 'tools'],
])('uses the pane actions for %s without sending a prompt', async (words, kind) => {
  await run(words);
  expect(f.queue).toHaveBeenCalledWith('tab-c1', 'm1', expect.objectContaining({ k: kind }));
  expect(f.shell).not.toHaveBeenCalled();
  expect(f.send).not.toHaveBeenCalled();
});
it('opens an existing or fresh project console on a direct request only and never injects keystrokes', async () => {
  expect(await desktopWords('Открой консоль проекта', m, undefined, false)).toContain('произнесите');
  expect(f.shell).not.toHaveBeenCalled();
  f.call.mockResolvedValueOnce({ active: true });
  f.shell.mockResolvedValueOnce('shell:1');
  expect(await run('Открой консоль проекта')).toBe('Консоль проекта открыта.');
  expect(f.shell).toHaveBeenCalledWith('m1', 'tab-c1', 'reuse', 'tab-c1', expect.any(Function));
  expect(controlCommand('Открой консоль проекта и запусти команду')).toBeNull();
  f.call.mockResolvedValueOnce({ active: true });
  f.shell.mockResolvedValueOnce(undefined);
  expect(await run('Open project shell')).toContain('Не удалось');
  expect(f.send).not.toHaveBeenCalled();
});
it('finds a phrase and navigates only in the current page with a bounded command', async () => {
  await run('Найди на странице «Сеансы»');
  expect(f.call).toHaveBeenLastCalledWith('desktop.call', {
    op: 'control.page',
    args: { chat: 'tab-c1', action: 'find', text: 'Сеансы' },
  });
  for (const [phrase, action] of [
    ['В начало страницы', 'top'],
    ['В конец страницы', 'bottom'],
    ['Назад в браузере', 'back'],
    ['Следующее совпадение', 'next'],
    ['Предыдущее совпадение', 'previous'],
    ['Закрой поиск на странице', 'clear'],
  ]) {
    await run(phrase!);
    expect(f.call).toHaveBeenLastCalledWith('desktop.call', {
      op: 'control.page',
      args: { chat: 'tab-c1', action },
    });
  }
  f.call.mockClear();
  await run('Найди на странице ' + 'x'.repeat(121));
  await desktopWords('обнови страницу', m, undefined, false);
  expect(f.call).not.toHaveBeenCalled();
  expect(f.send).not.toHaveBeenCalled();
});
it('uses a single native pane and scrolls that chat only', async () => {
  await run('Открой example.com/Home');
  const update = f.pane.mock.calls[0][2];
  const next = update({ tabs: [], view: {}, unread: [] });
  expect(next.view['desktop-browser-location']).toBe('mac');
  expect(next.view['browser-open-url'].url).toBe('https://example.com/Home');
  expect(update(next).tabs).toHaveLength(1);
  await run('Пролистай страницу вниз');
  expect(f.call).toHaveBeenCalledWith('desktop.call', {
    op: 'control.scroll',
    args: { chat: 'tab-c1', direction: 'down' },
  });
});
it.each([
  'На компьютере открой Заметки',
  'Пожалуйста, на моём Маке открой Safari',
  'через компьютер, пожалуйста, пролистай вниз',
  'Управляй компьютером!',
])('asks the native app for help without granting a device: %s', async (text) => {
  f.call.mockResolvedValueOnce('Откройте настройки доступа');
  expect(await run(text)).toBe('Откройте настройки доступа');
  expect(f.call).toHaveBeenCalledWith('desktop.call', {
    op: 'control.help',
    args: { chat: 'tab-c1', machine: m },
  });
  expect(f.send).not.toHaveBeenCalled();
});
it('does not trust non-string replies or unsupported control.help and drops stale replies', async () => {
  const text = 'на компьютере';
  const fallback = 'В параметрах управления откройте „Компьютер“ и свяжите текущий чат.';
  f.call.mockResolvedValueOnce({ status: 'Прослушивание' }).mockRejectedValueOnce(new Error('unsupported'));
  expect(await run(text)).toBe(fallback);
  expect(await run(text)).toBe(fallback);
  f.call.mockImplementationOnce(async () => {
    f.path = '/c/tab-c2';
    return 'old';
  });
  expect(await run(text)).toContain('Чат изменился');
  expect(f.send).not.toHaveBeenCalled();
  expect(controlCommand('Как работать через компьютер?')).toBeNull();
  expect(controlCommand('Управляй компьютерометрией')).toBeNull();
});
it('refuses to borrow a later grant, including a re-arm on the same device', async () => {
  const id = 'tab-c1' as ConvId;
  const grant = { chat: id, machine: m, device: 'dv_123456' };
  const before = captureVoiceControl(id, m);
  linkControl(grant);
  expect(before(id, m)).toBeUndefined();
  const control = captureVoiceControl(id, m);
  expect(control(id, m)).toEqual({ device: grant.device, computer: true });
  expect(control('tab-c2' as ConvId, m)).toBeUndefined();
  expect(control(id, 'm2' as MachineId)).toBeUndefined();
  f.path = '/c/tab-c2';
  expect(control(id, m)).toBeUndefined();
  f.path = '/c/tab-c1';
  linkControl(null);
  linkControl(grant);
  expect(control(id, m)).toBeUndefined();
  expect(await desktopWords('на маке открой Safari', m, undefined, true, control)).toContain(
    'Привязка изменилась',
  );
  expect(await run('управляй компьютером')).toContain('уже связан');
  expect(f.send).not.toHaveBeenCalled();
});
it('only the linked conversation gets the desktop, without changing user words', async () => {
  const text = 'На компьютере открой Заметки';
  await run(text);
  expect(f.send).not.toHaveBeenCalled();
  linkControl({ chat: 'tab-c1', machine: m, device: 'dv_123456' });
  await run(text);
  expect(f.send).toHaveBeenCalledWith(
    m,
    expect.objectContaining({
      text,
      conversationId: 'tab-c1',
      desktop: { device: 'dv_123456', computer: true },
    }),
  );
  f.path = '/c/tab-c2';
  await run(text);
  expect(f.send).toHaveBeenCalledTimes(1);
});
it('resolves a real board and edits only the selection of a mounted editor with undo', async () => {
  await run('Открой проект Синопии Продажи, страница Сеансы в редакторе');
  expect(f.go).toHaveBeenCalledWith(
    expect.objectContaining({ id: 'demo', machine: m, page: 'seats.board', edit: true }),
  );
  expect(await run('Открой макет Закрытый в редакторе')).toContain('Нет прав');
  f.path = '/designly/demo?edit=1&m=m1';
  const close = offerControlBoard({
    design: 'demo',
    machine: m,
    chat: 'tab-c1' as ConvId,
    file: '/project/seats.board',
    selection: () => 'Heading',
  });
  f.edit.mockResolvedValue({ changed: true });
  f.undo.mockResolvedValue({ changed: true });
  await run('На этой доске сделай заголовок крупнее');
  expect(f.edit).toHaveBeenCalledWith(m, {
    file: '/project/seats.board',
    chat: 'tab-c1',
    selection: 'Heading',
    ask: 'сделай заголовок крупнее',
  });
  await run('На доске отмени');
  expect(f.undo).toHaveBeenCalledWith(m, '/project/seats.board');
  close();
  await run('В Синопии покрась кнопку');
  expect(f.edit).toHaveBeenCalledTimes(1);
});

it('opens a settings subpage from the control bar without sending anything', async () => {
  f.go.mockImplementationOnce(() => {
    f.path = '/settings/takes';
  });
  expect(await run('Привет, Harnessly, открой настройки записей')).toContain('настройки');
  expect(f.go).toHaveBeenCalledWith({ kind: 'settings', section: 'takes' });
  expect(f.call).toHaveBeenCalledWith('desktop.call', { op: 'control.reveal', args: {} });
  expect(f.send).not.toHaveBeenCalled();
});
it('waits for the appearance readback and does not retry failed preferences in chat', async () => {
  f.call.mockResolvedValueOnce(undefined).mockResolvedValueOnce({ appearance: { 'hl-theme': 'light' } });
  expect(await run('Switch to dark mode')).toContain('Не удалось');
  expect(f.call).toHaveBeenCalledWith('desktop.call', {
    op: 'appearance.set',
    args: { values: { 'hl-theme': 'dark' } },
  });
  f.call.mockResolvedValueOnce(undefined).mockResolvedValueOnce({ appearance: { 'hl-theme': 'dark' } });
  expect(await run('Включи тёмную тему')).toBe('Тёмная тема.');
  expect(localStorage.getItem('hl-theme')).toBe('dark');
  localStorage.removeItem('hl-theme');
  expect(f.send).not.toHaveBeenCalled();
});
it('consumes sensitive settings requests without a native call or chat fallback', async () => {
  expect(await run('Enable microphone')).toContain('вручную');
  expect(await run('Включи автоподтверждение')).toContain('вручную');
  expect(f.call).not.toHaveBeenCalled();
  expect(f.send).not.toHaveBeenCalled();
});

it('recognizes a short request to show the current chat', () => {
  for (const phrase of ['Открой чат', 'Покажи текущий чат.', 'Open chat'])
    expect(controlCommand(phrase)).toEqual({ kind: 'chat', name: '' });
});

it('does not edit a stale board or selection while the editor is switching pages', async () => {
  let selected = 'title';
  const release = offerControlBoard({
    design: 'demo',
    machine: m,
    chat: 'tab-c1' as ConvId,
    file: '/project/active.dc.html',
    selection: () => selected,
  });
  const words = 'На этой доске сделай заголовок крупнее';
  try {
    f.path = '/designly/demo?edit=1&m=m1&page=next.dc.html';
    expect(await run(words)).toContain('Дождитесь');
    expect(await run('На доске отмени')).toContain('Дождитесь');
    f.path = '/designly/demo?edit=1&m=m1&page=active.dc.html';
    expect(await desktopWords(words, m, undefined, false)).toContain('Повторите');
    const editing = run(words);
    selected = 'another';
    expect(await editing).toContain('Доска сменилась');
    expect(f.edit).not.toHaveBeenCalled();
    expect(f.undo).not.toHaveBeenCalled();
  } finally {
    release();
  }
});
