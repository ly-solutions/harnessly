// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { IConn } from '@/next/features/connections/api';
import type { IMcpServer } from '@/next/features/connections/mcp-api';
import { HUB_AUTH, readSpec, type IConnectorConn } from '@/next/features/connectors/api';
import { pinLocale, t } from '@/next/i18n';
import { clearDraft, draftText, NEW_CHAT, setDraftText } from '@/next/stores/drafts';

const stub = vi.hoisted(() => ({
  unified: false,
  loadConnections: vi.fn(),
  loadMcp: vi.fn(),
  loadConnectors: vi.fn(),
  loadCliConnections: vi.fn(),
  addMcp: vi.fn(),
  connectLink: vi.fn(),
  connectConnector: vi.fn(),
  goTo: vi.fn(),
}));
vi.mock('@/platform/config', async (original) => {
  const actual = await original<typeof import('@/platform/config')>();
  return {
    ...actual,
    appConfig: () => {
      const config = actual.appConfig();
      return { ...config, features: { ...config.features, 'unified-connections': stub.unified } };
    },
  };
});
vi.mock('@/next/features/connections/api', async (original) => ({
  ...(await original<typeof import('@/next/features/connections/api')>()),
  loadConnections: stub.loadConnections,
  connectLink: stub.connectLink,
}));
vi.mock('@/next/features/connections/mcp-api', async (original) => ({
  ...(await original<typeof import('@/next/features/connections/mcp-api')>()),
  loadMcp: stub.loadMcp,
  addMcp: stub.addMcp,
}));
vi.mock('@/next/features/connectors/api', async (original) => ({
  ...(await original<typeof import('@/next/features/connectors/api')>()),
  loadConnectors: stub.loadConnectors,
  connectConnector: stub.connectConnector,
}));
vi.mock('@/next/features/connections/cli-api', async (original) => ({
  ...(await original<typeof import('@/next/features/connections/cli-api')>()),
  loadCliConnections: stub.loadCliConnections,
}));
vi.mock('@/next/routes/routes', async (original) => ({
  ...(await original<typeof import('@/next/routes/routes')>()),
  goTo: stub.goTo,
}));

import { ConnectionsPage } from '@/next/bindings/settings-connections';
import { ROUTE } from '@/next/routes/routes';

const ready = <T,>(value: T) => ({ ok: true, value });
const jira: IConn = {
  id: 'record-1',
  kind: 'jira',
  name: 'Jira Work',
  baseUrl: 'https://work.example.test/jira',
  deployment: 'self-hosted',
  version: '',
  login: 'ops',
  capabilities: ['issues'],
  me: null,
  state: 'ok',
  primary: true,
  env: false,
};
const mcp: IMcpServer = {
  id: 'record-1',
  name: 'Jira Work',
  slug: 'work',
  url: 'https://work.example.test/mcp?private=value',
  transport: 'http',
  auth: 'header',
  headerName: 'Authorization',
  catalogId: 'jira-catalog',
  enabled: true,
  state: 'ok',
  me: 'ops',
  tools: [{ name: 'admin_example', description: '' }],
  oauthUnavailable: false,
  env: [],
  problem: '',
  guide: '',
  custom: null,
  agent: null,
};
const bot: IConnectorConn = {
  id: 'bot',
  connector: 'telegram',
  kind: 'chat',
  name: 'Telegram bot',
  account: '@example_bot',
  state: 'ok',
  error: '',
  warning: '',
  next: null,
  shown: [],
  hubPending: false,
  secrets: [],
  exactRecipe: false,
  remoteOnly: false,
  hub: {
    sourceRouting: 'portable',
    managed: true,
    connection: 'hub-bot',
    machine: 'other',
    machineName: 'Office machine',
    here: false,
    online: false,
    epoch: 1,
    lastOk: 1,
    waiting: '',
    auth: HUB_AUTH.noPath,
  },
};

beforeAll(() => {
  pinLocale('en');
  window.matchMedia = (query) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  });
});
beforeEach(() => {
  vi.resetAllMocks();
  stub.unified = true;
  stub.loadConnections.mockResolvedValue(ready([jira]));
  stub.loadMcp.mockResolvedValue(ready({ servers: [mcp], catalog: [] }));
  stub.loadCliConnections.mockResolvedValue(ready([]));
  stub.loadConnectors.mockResolvedValue(
    ready({
      catalog: [
        readSpec({
          id: 'telegram',
          kind: 'chat',
          title: { en: 'Telegram bot' },
          actions: [{ name: 'send', title: { en: 'Send through the bot' } }],
        }),
      ],
      connections: [bot],
      ruled: [],
      hubAvailable: false,
      hubConfigured: true,
      hubWaiting: [],
    }),
  );
});
afterEach(() => {
  cleanup();
  clearDraft(NEW_CHAT);
});

const accountRows = (name: string) =>
  screen
    .queryAllByRole('button', { name: new RegExp(name) })
    .filter((el) => el.classList.contains('hx-lk__tile'));

describe('Settings → Connections', () => {
  it('keeps the old settings when the flag is off', async () => {
    stub.unified = false;
    render(<ConnectionsPage machine="m" />);
    await screen.findByRole('button', { name: /Actions for.*Jira Work/ });
    expect(screen.queryByRole('button', { name: /My connections/ })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Connect in chat' })).toBeNull();
  });

  it('shows both records even when name, host, identity and record ID match; manages the exact MCP record', async () => {
    const { rerender } = render(<ConnectionsPage machine="m" />);
    await waitFor(() => expect(accountRows('Jira Work')).toHaveLength(2));
    expect(screen.queryByRole('button', { name: 'Manage connection' })).toBeNull();
    fireEvent.click(accountRows('Jira Work')[1]!);
    const item = document.querySelector('.hx-lk__cp')! as HTMLElement;
    expect(within(item).getByText('Tools: 1')).toBeTruthy();
    expect(within(item).getByText('Not reported by provider')).toBeTruthy();
    expect(item.textContent).not.toContain('private=value');
    fireEvent.click(screen.getByRole('button', { name: 'Manage connection' }));
    expect(stub.goTo).toHaveBeenCalledWith({
      kind: ROUTE.settings,
      section: 'connections',
      item: 'record-1',
    });
    rerender(<ConnectionsPage machine="m" item="record-1" />);
    expect(screen.queryByRole('button', { name: 'Connect in chat' })).toBeNull();
    rerender(<ConnectionsPage machine="m" />);
    expect(accountRows('Jira Work')[1]!.getAttribute('aria-current')).toBe('true');
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: '  OFFICE  ' } });
    expect(screen.getByText('No matching connections')).toBeTruthy();
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: '  @EXAMPLE_BOT  ' } });
    expect(accountRows('Jira Work')).toHaveLength(0);
    expect(accountRows('Telegram bot')).toHaveLength(1);
  });

  it('reports OAuth scopes and connector grants (read-write by default, confirm when enabled) separately from unknown grants', async () => {
    stub.loadMcp.mockResolvedValueOnce(
      ready({ servers: [{ ...mcp, auth: 'oauth', scopes: ['read:issues', 'write:comments'] }], catalog: [] }),
    );
    render(<ConnectionsPage machine="m" />);
    await waitFor(() => expect(accountRows('Jira Work')).toHaveLength(2));
    fireEvent.click(accountRows('Jira Work')[1]!);
    expect(screen.getByText('read:issues')).toBeTruthy();
    expect(screen.getByText('write:comments')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'My connections' }));
    fireEvent.click(accountRows('Telegram bot')[0]!);
    expect(screen.getByText('Read and write')).toBeTruthy();
  });

  it('reports a route problem separately from declared operations and retries only the failing feed', async () => {
    stub.loadMcp.mockResolvedValueOnce({ r: 'failed', code: 'http', status: 500 });
    render(<ConnectionsPage machine="m" />);
    await screen.findByText('Could not load: MCP and APIs');
    const row = accountRows('Telegram bot')[0]!;
    expect(within(row).getByText('No route')).toBeTruthy();
    fireEvent.click(row);
    expect(screen.getByText('Send through the bot')).toBeTruthy();
    expect(screen.getByText('Read and write')).toBeTruthy();
    expect(stub.loadMcp).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    fireEvent.click(screen.getByRole('button', { name: 'My connections' }));
    await waitFor(() => expect(accountRows('Jira Work')).toHaveLength(2));
    expect(stub.loadMcp).toHaveBeenCalledTimes(2);
    expect(stub.loadConnectors).toHaveBeenCalledTimes(1);
    expect(stub.loadConnections).toHaveBeenCalledTimes(1);
  });

  it('opens Catalog separately and prepares an unsent draft without replacing existing text', async () => {
    setDraftText(NEW_CHAT, 'Already here');
    render(<ConnectionsPage machine="m" />);
    await waitFor(() => expect(accountRows('Jira Work')).toHaveLength(2));
    fireEvent.click(screen.getByRole('button', { name: 'Catalog' }));
    expect(screen.queryByRole('searchbox', { name: 'Search connections' })).toBeNull();
    expect(screen.getByRole('searchbox', { name: 'Search services or paste a link…' })).toBeTruthy();
    const connect = screen.getByRole('button', { name: 'Connect in chat' });
    fireEvent.click(connect);
    fireEvent.click(connect);
    expect(draftText(NEW_CHAT)).toBe(`Already here\n\n${t('next.connections.accounts.draft')}`);
    expect(stub.goTo).toHaveBeenCalledWith({ kind: ROUTE.home });
    for (const write of [stub.addMcp, stub.connectLink, stub.connectConnector])
      expect(write).not.toHaveBeenCalled();
  });

  it('goes from the catalog tile to the form of that connector, and shows its QR code there', async () => {
    const account = readSpec({
      id: 'telegram-account',
      kind: 'chat',
      title: { en: 'Telegram account' },
      signIn: { en: 'Two steps: the keys, then the QR code' },
      fields: [{ id: 'apiId', type: 'number', label: { en: 'api_id' } }],
    });
    const mail = readSpec({ id: 'imap', kind: 'mail', title: { en: 'Mail (IMAP)' } });
    stub.loadConnectors.mockResolvedValue(
      ready({
        catalog: [mail, account],
        connections: [bot],
        ruled: [],
        hubAvailable: false,
        hubConfigured: false,
        hubWaiting: [],
      }),
    );
    const image = 'data:image/png;base64,iVBORw0KGgo=';
    stub.connectConnector.mockResolvedValue(
      ready({
        ...bot,
        id: 'cx1',
        connector: 'telegram-account',
        name: 'Telegram',
        account: 'Telegram',
        hub: null,
        next: { text: 'Scan the code in Telegram', url: '', image },
      }),
    );
    const { container } = render(<ConnectionsPage machine="m" />);
    await waitFor(() => expect(accountRows('Jira Work')).toHaveLength(2));
    fireEvent.click(screen.getByRole('button', { name: 'Catalog' }));
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search services or paste a link…' }), {
      target: { value: 'telegram' },
    });
    fireEvent.click(accountRows('Telegram account')[0]!);
    // The chosen form is open at once, without the other connectors and other connections.
    expect(screen.getByText('Two steps: the keys, then the QR code')).toBeTruthy();
    expect(screen.queryByText('Mail (IMAP)')).toBeNull();
    expect(container.querySelectorAll('.hx-cx-card')).toHaveLength(1);
    expect(container.querySelector('.hx-cx-row__acts')).toBeNull();
    fireEvent.change(screen.getByLabelText('api_id'), { target: { value: '1' } });
    fireEvent.click(screen.getByRole('button', { name: 'Connect' }));
    expect(await screen.findByText('Scan the code in Telegram')).toBeTruthy();
    expect(container.querySelector('img.hx-cx-row__qr')?.getAttribute('src')).toBe(image);
  });

  it('lists CLI tools with their scopes and sign-in controls in the unified view', async () => {
    stub.loadCliConnections.mockResolvedValueOnce(
      ready([
        {
          id: 'gh',
          tool: 'gh',
          name: 'GitHub CLI',
          host: 'github.com',
          identity: 'alice',
          state: 'ok',
          scopes: ['repo', 'read:org'],
          capabilities: ['code', 'issues'],
          canLogin: true,
          detail: '',
        },
      ]),
    );
    render(<ConnectionsPage machine="m" />);
    await waitFor(() => expect(accountRows('GitHub CLI')).toHaveLength(1));
    fireEvent.click(accountRows('GitHub CLI')[0]!);
    expect(screen.getByText('repo')).toBeTruthy();
    expect(screen.getByText('read:org')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Sign in with token' })).toBeTruthy();
  });
});
