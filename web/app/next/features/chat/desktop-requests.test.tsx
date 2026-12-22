// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { pinLocale } from '@/next/i18n';
import * as config from '@/platform/config';
import ChatDesktopPermissions from './desktop-permissions';
import ChatDesktopRequests from './desktop-requests';

const hub = 'https://hub.example.com';
const requests = `${hub}/api/me/desktop-requests`;
const agent = { machineId: 'm-owner', conversationId: 'tab-open' };
const card = { requestId: 'request-card', agent, expiresAt: Date.now() + 60_000 };

beforeEach(() => {
  pinLocale('en');
  const current = config.appConfig();
  vi.spyOn(config, 'appConfig').mockReturnValue({ ...current, hubUrl: hub });
});
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  pinLocale(null);
});

it('opens an enable card only for this machine and chat, then posts the decision by ID', async () => {
  const fetchMock = vi.fn<typeof fetch>();
  fetchMock
    .mockResolvedValueOnce(
      Response.json({
        requests: [
          { ...card, kind: 'enableDevices' },
          {
            ...card,
            requestId: 'wrong-machine',
            kind: 'enableDevices',
            agent: { ...agent, machineId: 'm-other' },
          },
          {
            ...card,
            requestId: 'wrong-chat',
            kind: 'enableDevices',
            agent: { ...agent, conversationId: 'tab-other' },
          },
        ],
      }),
    )
    .mockResolvedValueOnce(Response.json({ state: 'allowed' }));
  vi.stubGlobal('fetch', fetchMock);

  render(<ChatDesktopRequests machine={agent.machineId} conversation="tab-open" />);
  fireEvent.click(await screen.findByRole('button', { name: 'Enable' }));
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Enable' })).toBeNull());
  expect(fetchMock).toHaveBeenNthCalledWith(
    1,
    `${requests}?machineId=m-owner&conversationId=tab-open`,
    expect.objectContaining({ credentials: 'include' }),
  );
  expect(fetchMock).toHaveBeenNthCalledWith(
    2,
    `${requests}/request-card`,
    expect.objectContaining({ method: 'POST', credentials: 'include', body: '{"decision":"allow"}' }),
  );
});

it('links to the app when the account has no paired Mac', async () => {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () =>
      Response.json({
        requests: [{ ...card, kind: 'openMacApp' }],
      }),
    ),
  );
  render(<ChatDesktopRequests machine={agent.machineId} conversation="tab-open" />);
  const link = await screen.findByRole('link', { name: 'Open Harnessly' });
  expect(link.getAttribute('href')).toBe(`harnessly://add-workspace?url=${encodeURIComponent(hub)}`);
  // The button does nothing without the app, and a laptop on Harnessly Connect is not a paired Mac.
  expect(screen.getByRole('link', { name: 'Download' }).getAttribute('href')).toContain(
    'desktop-cef-nightly',
  );
  expect(screen.getByText(/connected with Harnessly Connect does not give/)).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Enable' })).toBeNull();
});

it('refreshes device permissions straight after opting in despite a prior disabled response', async () => {
  const devices = `${hub}/api/me/devices`;
  let enabled = false;
  const fetchMock = vi.fn(async (input: string) => {
    if (input === `${requests}/request-card`) {
      enabled = true;
      return Response.json({ state: 'allowed' });
    }
    if (input.startsWith(`${requests}?`)) {
      return Response.json({ requests: [{ ...card, kind: 'enableDevices' }] });
    }
    if (input === devices) {
      return enabled
        ? Response.json({ devices: [{ id: 'my-mac', name: 'Mac', os: 'macos', online: true }] })
        : Response.json({ error: 'not_enabled' }, { status: 404 });
    }
    if (input === `${devices}/my-mac/permission-requests`) {
      return Response.json({
        requests: [{ ...card, requestId: 'browser', kind: 'browser', deviceId: 'my-mac' }],
      });
    }
    throw new Error(`Unexpected request ${input}`);
  });
  vi.stubGlobal('fetch', fetchMock);
  const { container } = render(
    <>
      <ChatDesktopPermissions machine={agent.machineId} machineName="Workspace" conversation="tab-open" />
      <ChatDesktopRequests machine={agent.machineId} conversation="tab-open" />
    </>,
  );
  await waitFor(() => expect(fetchMock.mock.calls.some(([input]) => input === devices)).toBe(true));
  expect(container.querySelector('[data-desktop-permission=browser]')).toBeNull();
  fireEvent.click(await screen.findByRole('button', { name: 'Enable' }));
  await waitFor(() => expect(container.querySelector('[data-desktop-permission=browser]')).not.toBeNull());
});
