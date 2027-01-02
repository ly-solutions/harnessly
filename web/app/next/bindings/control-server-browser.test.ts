// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { desktopWords, linkControl } from './desktop-commands';
import { controlCommand } from './control-words';

const f = vi.hoisted(() => ({
  path: '/c/tab-current',
  connected: true,
  feature: true,
  busy: false,
  native: true,
  run: vi.fn(),
  send: vi.fn(),
  pane: vi.fn(),
  profile: vi.fn(),
  socket: vi.fn(),
  close: vi.fn(),
  call: vi.fn(),
  status: 'up',
  profileId: 'server',
  beforeStatus: () => {},
}));
vi.mock('@/platform/router', () => ({
  default: {
    get asPath() {
      return f.path;
    },
  },
}));
vi.mock('@/next/lib/native/native', () => ({
  nativeShellNow: () => (f.native ? { has: () => true, call: f.call } : undefined),
}));
vi.mock('@/next/commands', () => ({ sendMessage: f.send }));
vi.mock('@/next/commands/run', () => ({ runCommand: f.run }));
vi.mock('@/next/commands/send-line', () => ({ nextUnsent: () => null }));
vi.mock('@/next/core/net/machine', () => ({
  runtimeSocket: (path: string, machine: string) => path + '&machine=' + machine,
}));
vi.mock('@/next/core/ids', () => ({ uuidv7: () => 'single-id' }));
vi.mock('@/next/features/browser/profiles-api', () => ({ loadConversationProfiles: f.profile }));
vi.mock('@/next/stores/chat-state', () => ({ sendModeNow: () => 'steer' }));
vi.mock('@/next/stores/connection', () => ({
  connectionStore: { get: () => ({ k: f.connected ? 'live' : 'offline' }) },
}));
vi.mock('@/next/stores/machines', () => ({ hasFeature: () => f.feature }));
vi.mock('@/next/stores/conversation', () => ({ queueStore: { get: () => ({ items: [], paused: null }) } }));
vi.mock('@/next/stores/conversations', () => ({
  conversationsByActivity: () => [],
  conversationsStore: {
    get: (id: string) => ({ id, machineId: 'vm', state: { k: f.busy ? 'working' : 'ready' } }),
  },
}));
vi.mock('@/next/stores/pane-state', () => ({
  chatPaneOf: () => ({ view: { 'desktop-browser-location': 'mac' } }),
  chatPanes: { update: f.pane },
}));
const run = (text = 'В серверном браузере проверь Example.org/A') => desktopWords(text, 'other-machine');
beforeEach(() => {
  vi.clearAllMocks();
  Object.assign(f, {
    path: '/c/tab-current',
    connected: true,
    feature: true,
    busy: false,
    native: true,
    status: 'up',
    profileId: 'server',
    beforeStatus: () => {},
  });
  linkControl(null);
  f.profile.mockResolvedValue({ current: { id: 'server', kind: 'managed' } });
  f.run.mockReturnValue({ done: Promise.resolve({ k: 'done', result: { r: 'queued' } }) });
  vi.stubGlobal(
    'WebSocket',
    class {
      onmessage?: (event: MessageEvent) => void;
      close = f.close;
      constructor(url: string) {
        f.socket(url);
        queueMicrotask(() => {
          f.beforeStatus();
          this.onmessage?.(
            new MessageEvent('message', {
              data: JSON.stringify({ t: 'status', state: f.status, profile: { id: f.profileId } }),
            }),
          );
        });
      }
    },
  );
});
afterEach(() => {
  vi.unstubAllGlobals();
  linkControl(null);
  expect(f.send).not.toHaveBeenCalled();
  expect(f.call).not.toHaveBeenCalled();
});

it('reserves only an explicit prefix and preserves case', () => {
  expect(controlCommand('Привет, Harnessly, в серверном браузере: Найди ABC')).toEqual({
    kind: 'server-browser',
    words: 'Найди ABC',
  });
  expect(controlCommand('Please, in the server browser, Find ABC')).toEqual({
    kind: 'server-browser',
    words: 'Find ABC',
  });
  expect(controlCommand('расскажи о работе в серверном браузере')).toBeNull();
  expect(controlCommand('in the server browsers')).toBeNull();
});
it('sends one prompt for the active machine without granting or attaching anything', async () => {
  expect(await run()).toBe('Сервер принял задачу в очередь.');
  expect(f.profile).toHaveBeenCalledWith('vm', 'tab-current');
  expect(f.socket).toHaveBeenCalledWith('/api/agent-browser?conv=tab-current&machine=vm');
  expect(f.close).toHaveBeenCalledOnce();
  expect(f.run).toHaveBeenCalledOnce();
  expect(f.run).toHaveBeenCalledWith(
    'vm',
    'send',
    {
      clientId: 'single-id',
      conversationId: 'tab-current',
      mode: 'queue',
      kind: 'prompt',
      attachmentIds: [],
      text: expect.stringMatching(/chrome_\*[\s\S]*проверь Example\.org\/A$/),
    },
    'single-id',
  );
  const pane = {
    active: 'files',
    tabs: [{ id: 'files' }],
    open: false,
    view: { 'desktop-browser-location': 'mac', other: true },
  };
  expect(f.pane.mock.calls[0][2](pane)).toEqual({
    ...pane,
    view: { ...pane.view, 'desktop-browser-location': 'machine' },
  });
});
it('works from web voice too and waits for a done result', async () => {
  f.native = false;
  let finish!: (result: unknown) => void;
  f.run.mockReturnValueOnce({
    done: new Promise((resolve) => {
      finish = resolve;
    }),
  });
  const pending = run('In the server browser check the page');
  await vi.waitFor(() => expect(f.run).toHaveBeenCalledOnce());
  expect(f.pane).not.toHaveBeenCalled();
  expect(await run()).toContain('ещё не подтверждена');
  finish({ k: 'done', result: { r: 'accepted' } });
  expect(await pending).toContain('принял задачу в очередь');
  expect(f.run).toHaveBeenCalledOnce();
});
it.each([
  'в серверном браузере',
  'in the server browser: !ls',
  'в серверном браузере /clear',
  'в серверном браузере ' + 'x'.repeat(2001),
])('consumes invalid requests', async (text) => {
  expect(await run(text)).toContain('Укажите задачу');
  expect(f.run).not.toHaveBeenCalled();
});
it('refuses a linked chat before contacting the browser', async () => {
  linkControl({ chat: 'tab-current', machine: 'vm', device: 'dv_123456' });
  expect(await run()).toContain('снимите связь');
  expect(f.profile).not.toHaveBeenCalled();
  expect(f.run).not.toHaveBeenCalled();
});
it('rejects attached profiles and failed reads without fallback', async () => {
  f.profile
    .mockResolvedValueOnce({ current: { id: 'server', kind: 'attached' } })
    .mockRejectedValueOnce(new Error('offline'));
  expect(await run()).toContain('серверный профиль');
  expect(await run()).toContain('недоступен');
  expect(f.socket).not.toHaveBeenCalled();
  expect(f.run).not.toHaveBeenCalled();
});
it.each([
  { connected: false },
  { feature: false },
  { busy: true },
  { path: '/' },
  { status: 'error' },
  { profileId: 'changed' },
  {
    beforeStatus: () => {
      f.path = '/c/tab-other';
    },
  },
  { beforeStatus: () => linkControl({ chat: 'tab-current', machine: 'vm', device: 'dv_123456' }) },
])('consumes invalid or stale targets %o', async (state) => {
  Object.assign(f, state);
  expect(await run()).toBeTruthy();
  expect(f.run).not.toHaveBeenCalled();
  expect(f.pane).not.toHaveBeenCalled();
});
it('does not reroute a refused send', async () => {
  f.run.mockReturnValueOnce({
    done: Promise.resolve({ k: 'failed', failure: { r: 'refused', code: 'forbidden' } }),
  });
  expect(await run()).toContain('отклонил');
  expect(f.run).toHaveBeenCalledOnce();
  expect(f.pane).not.toHaveBeenCalled();
});
it('does not retry or report success for an uncertain send', async () => {
  f.run.mockReturnValueOnce({
    done: Promise.resolve({ k: 'failed', failure: { r: 'failed', code: 'timeout' } }),
  });
  expect(await run()).toContain('Нет подтверждения');
  expect(f.run).toHaveBeenCalledOnce();
  expect(f.pane).not.toHaveBeenCalled();
});
