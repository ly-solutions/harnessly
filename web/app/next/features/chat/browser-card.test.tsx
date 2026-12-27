// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { pinLocale } from '@/next/i18n';
import { ImageHost } from '@/next/features/chat/image-card';
import BrowserCard, { clearBrowserPreviewCache, isBrowserTool } from '@/next/features/chat/browser-card';
import { groupSteps } from '@/next/features/chat/steps';
import type { ToolEntry } from '@/next/features/chat/types';
import { chatPaneOf, chatPanes, resetChatPanes } from '@/next/stores/pane-state';
import type { ConvId, MachineId } from '@/next/protocol/v2';

const MACHINE = 'machine-1' as MachineId;
const CONV = 'conv-1' as ConvId;

class MockWebSocket {
  static instances: MockWebSocket[] = [];
  url: string;
  binaryType = 'blob';
  onmessage: ((event: MessageEvent<string | ArrayBuffer>) => void) | null = null;
  onclose: ((event: CloseEvent) => void) | null = null;
  closed = false;
  constructor(url: string) {
    this.url = url;
    MockWebSocket.instances.push(this);
  }
  close() {
    this.closed = true;
  }
}

const tool = (id: string, name: string, summary = ''): ToolEntry => ({
  t: 'tool',
  id,
  turnId: 't1',
  rev: 1,
  toolUseId: id,
  tool: name,
  summary,
  ok: true,
  output: null,
  at: 1,
});

beforeAll(() => pinLocale('ru'));

beforeEach(() => {
  MockWebSocket.instances = [];
  vi.stubGlobal('WebSocket', MockWebSocket);
  clearBrowserPreviewCache();
  resetChatPanes();
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe('isBrowserTool & groupSteps', () => {
  it('recognizes bare and MCP-prefixed chrome_* tools and groups consecutive calls', () => {
    const t1 = tool('1', 'chrome_open', 'https://example.com');
    const t2 = tool('2', 'mcp__harnessly__chrome_click', 'Submit');
    const t3 = tool('3', 'Bash', 'ls');
    expect(isBrowserTool(t1)).toBe(true);
    expect(isBrowserTool(t2)).toBe(true);
    expect(isBrowserTool(t3)).toBe(false);

    const nodes = groupSteps([t1, t2, t3], true);
    expect(nodes).toHaveLength(2);
    expect(nodes[0]).toEqual({ kind: 'browser', tools: [t1, t2] });
    expect(nodes[1]).toEqual({ kind: 'entry', entry: t3 });
  });
});

describe('BrowserCard', () => {
  it('routes a full profile to cloud tab management even from the Mac browser', () => {
    chatPanes.update(CONV, MACHINE, (pane) => ({ ...pane, view: { 'desktop-browser-location': 'mac' } }));
    const failed = {
      ...tool('full', 'mcp__harnessly__chrome_navigate'),
      ok: false,
      output: { text: 'RUNTIME_BROWSER_MAX_TABS: browser profile full (8/8)', truncated: null },
    };
    render(
      <ImageHost.Provider value={{ machine: MACHINE, conv: CONV }}>
        <BrowserCard tools={[failed]} live={false} />
      </ImageHost.Provider>,
    );
    fireEvent.click(screen.getByRole('button', { name: /Управление вкладками/ }));
    chatPanes.flush();
    expect(chatPaneOf(CONV)).toMatchObject({
      open: true,
      active: 'agent-browser',
      view: {
        'desktop-browser-location': 'machine',
        'browser-manage-tabs': true,
        'browser-open-url': null,
      },
    });
  });
  it('streams tabs metadata when live, closes socket when finished, and opens sidebar on click', () => {
    const tools = [tool('b1', 'mcp__harnessly__chrome_open', 'https://twork.example/vpn')];
    const { rerender } = render(
      <ImageHost.Provider value={{ machine: MACHINE, conv: CONV }}>
        <BrowserCard tools={tools} live />
      </ImageHost.Provider>,
    );

    expect(MockWebSocket.instances).toHaveLength(1);
    expect(MockWebSocket.instances[0].url).toContain('/api/agent-browser?conv=conv-1');

    act(() => {
      MockWebSocket.instances[0].onmessage?.(
        new MessageEvent('message', {
          data: JSON.stringify({
            t: 'tabs',
            gen: 1,
            current: 'tab-1',
            agentTab: 'tab-1',
            following: true,
            tabs: [
              {
                id: 'tab-1',
                title: 'Обращения — TWork',
                url: 'https://twork.example/requests',
                owner: 'this',
                by: 'agent',
                viewport: { mode: 'fit', w: 1280, h: 800, dpr: 1 },
                crashed: false,
                control: 'agent',
                agentAt: 1,
              },
            ],
          }),
        }),
      );
    });

    expect(screen.getByText('Обращения — TWork')).toBeTruthy();
    expect(screen.getByText('twork.example · Встроенный браузер')).toBeTruthy();

    fireEvent.click(screen.getByRole('button'));
    chatPanes.flush();
    const pane = chatPaneOf(CONV);
    expect(pane.open).toBe(true);
    expect(pane.active).toBe('agent-browser');
    expect(pane.tabs.some((tab) => tab.kind === 'agent-browser')).toBe(true);

    rerender(
      <ImageHost.Provider value={{ machine: MACHINE, conv: CONV }}>
        <BrowserCard tools={tools} live={false} />
      </ImageHost.Provider>,
    );
    expect(MockWebSocket.instances[0].closed).toBe(true);
    expect(MockWebSocket.instances).toHaveLength(1);
  });

  it('does not open a socket for historical non-live browser cards', () => {
    const tools = [tool('b2', 'chrome_snapshot', 'Форма VPN')];
    render(
      <ImageHost.Provider value={{ machine: MACHINE, conv: CONV }}>
        <BrowserCard tools={tools} live={false} />
      </ImageHost.Provider>,
    );
    expect(MockWebSocket.instances).toHaveLength(0);
    expect(screen.getByText('Форма VPN')).toBeTruthy();
  });
});
