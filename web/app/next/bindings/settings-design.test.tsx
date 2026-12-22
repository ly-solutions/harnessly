// @vitest-environment jsdom
// A machine's page in Settings says which engine its designs get. The hub's bundle has it at once; a runtime without a
// hub has no bundle (404), and there the page asks the machine itself.
import { cleanup, render, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ISettingChangesHandle } from '@/next/bindings/settings-changes';
import { HostsSettingsPage } from '@/next/bindings/settings-general';
import { pinLocale } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';
import { putMachines, type FleetMachine } from '@/next/stores/machines';
import { resetSettingsBundlesForTest } from '@/next/stores/settings-bundle';

const M = 'm1' as MachineId;
const COMMAND = 'harnessly design engine fetch';
const own = { source: 'own', release: null, chrome: true, ffmpeg: false, fetch: COMMAND };

let engine: () => Response;
let bundle: () => Response;

beforeEach(() => {
  pinLocale('en');
  resetSettingsBundlesForTest();
  bundle = () => new Response('Not found', { status: 404 });
  engine = () => Response.json(own);
  vi.stubGlobal(
    'fetch',
    vi.fn((input: unknown) => {
      const url = String(input);
      if (url.includes('/settings/bundle')) return Promise.resolve(bundle());
      if (url.includes('/design/engine')) return Promise.resolve(engine());
      return Promise.resolve(new Response('Not found', { status: 404 }));
    }),
  );
  putMachines([
    {
      id: M,
      name: 'box',
      host: 'box',
      reach: 'online',
      lastSeenAt: null,
      agents: [],
    } as unknown as FleetMachine,
  ]);
});
afterEach(() => {
  cleanup();
  pinLocale(null);
  vi.unstubAllGlobals();
});

const changes: ISettingChangesHandle = {
  journal: { k: 'ready', changes: [] },
  marks: {},
  stampOf: () => '',
  refresh: () => undefined,
};

const show = () =>
  render(
    <HostsSettingsPage
      hubUrl={null}
      machine={M}
      item={M}
      now={0}
      pending={{ pending: new Map(), run: async () => undefined } as never}
      changes={changes}
      onOpenHost={() => undefined}
      onBack={() => undefined}
      onOpenAgent={() => undefined}
    />,
  );

/** The machine's tool with this name, as the page's grid shows it. */
const tool = (name: string) =>
  within(screen.getByText(name, { selector: '.hx-set__envt b' }).closest<HTMLElement>('.hx-set__envt')!);

describe('the designs of a machine in Settings', () => {
  it('asks a machine without a hub which engine and tools it has, and offers the command', async () => {
    show();
    expect(await screen.findByText(COMMAND)).toBeTruthy();
    expect(tool('Board engine').getByText('Built-in')).toBeTruthy();
    expect(tool('Chromium').getByText('Installed')).toBeTruthy();
  });

  it('names the engine and offers no command where the machine has none to offer', async () => {
    engine = () => Response.json({ ...own, fetch: '' });
    show();
    expect(await screen.findByText('Built-in')).toBeTruthy();
    expect(document.querySelector('.hx-set__command-text')).toBeNull();
  });

  it('keeps what the hub knows of a machine that does not answer', async () => {
    bundle = () => Response.json({ designEngine: own });
    engine = () => new Response('', { status: 503 });
    show();
    expect(await screen.findByText(COMMAND)).toBeTruthy();
  });
});
