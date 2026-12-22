// @vitest-environment jsdom
// The line under a setting that says for which machines it holds, from the runtime's answer to the buttons' call.
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

vi.mock('@/next/bindings/settings-watch', () => ({ useSettingsTick: () => 0 }));

import SettingPlacesSource from '@/next/bindings/settings-places';
import { SwitchRow } from '@/next/features/settings/rows';
import { pinLocale } from '@/next/i18n';

let where: Record<string, unknown>;
let calls: string[];

const json = (body: object) =>
  new Response(JSON.stringify(body), { status: 200, headers: { 'content-type': 'application/json' } });

beforeEach(() => {
  pinLocale('en');
  calls = [];
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : String(input), 'http://machine.example');
    const method = (init?.method ?? 'GET').toUpperCase();
    if (method === 'PUT') {
      calls.push(`${url.pathname.replace(/^.*\/settings-catalog/, '')} ${String(init?.body)}`);
      where['runtime.anyChat'] = { from: 'all', text: 'All your machines.', can: ['machine'] };
    }
    return json({ settings: Object.entries(where).map(([key, w]) => ({ key, where: w })), setting: {} });
  });
});
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

const row = (setting: string) => (
  <SwitchRow key={setting} label={setting} setting={setting} on onChange={() => undefined} />
);

it('says where a value holds and puts it to all machines', async () => {
  where = {
    'runtime.anyChat': { from: 'before', text: 'Only this machine: from before.', can: ['all', 'elsewhere'] },
    'runtime.default': { from: 'default', text: 'The default.', can: ['machine'] },
    'runtime.alone': { from: 'machine', text: 'This machine: it is in no hub.' },
    telemetry: { from: 'pinned', text: 'Set for this machine by DO_NOT_TRACK.' },
    'runtime.old': undefined,
  };
  render(
    <SettingPlacesSource machine="local">{Object.keys(where).map((key) => row(key))}</SettingPlacesSource>,
  );
  await screen.findByText(/from before/);
  expect(screen.queryByText('The default.')).toBeNull();
  expect(screen.queryByText(/in no hub/)).toBeNull();
  expect(screen.getByText(/DO_NOT_TRACK/)).toBeTruthy();
  expect(screen.getAllByRole('button')).toHaveLength(1);
  fireEvent.click(screen.getByRole('button', { name: 'Use on all my machines' }));
  await waitFor(() => expect(screen.getByText('All your machines.')).toBeTruthy());
  expect(calls).toEqual(['/runtime.anyChat/where {"to":"all"}']);
  expect(screen.getByRole('button', { name: 'Keep on this machine only' })).toBeTruthy();
});
