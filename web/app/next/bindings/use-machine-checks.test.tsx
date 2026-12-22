// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useMachineChecks } from '@/next/bindings/use-machine-checks';
import ChecksGroup from '@/next/features/settings/checks-group';
import { HostDetailPage } from '@/next/features/settings/hosts-page';
import type { IMachineRow } from '@/next/features/settings/machines';
import { pinLocale } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';

const toast = vi.fn();
vi.mock('@/next/ui/toast', () => ({ toast: (...a: unknown[]) => toast(...a) }));

const wire = (id: string, more: object = {}) => ({
  id,
  ok: false,
  title: id,
  detail: '',
  fix_command: '',
  fixable: true,
  ...more,
});
const list = [
  wire('custom:claude-proxy', {
    title: 'Company proxy',
    description: 'Claude does not answer without it',
    button: 'Connect',
    source: 'installation',
    texts: {
      title: { en: 'Company proxy', ru: 'Прокси компании' },
      description: { en: 'Claude does not answer without it' },
      button: { en: 'Connect', ru: 'Подключить' },
    },
  }),
  wire('local_bin_path'),
  wire('ffmpeg', { fixable: false, texts: { title: { ru: 'Нет звука' }, button: { ru: 'Поставить' } } }),
];

let posted: unknown[] = [];
let answerOfFix: () => Response;

beforeEach(() => {
  posted = [];
  toast.mockReset();
  answerOfFix = () => Response.json({ checks: list });
  vi.stubGlobal(
    'fetch',
    vi.fn((_url: string, init?: RequestInit) => {
      if (init?.method !== 'POST') return Promise.resolve(Response.json({ checks: list }));
      posted.push(JSON.parse(init.body as string));
      return Promise.resolve(answerOfFix());
    }),
  );
});
afterEach(() => {
  cleanup();
  pinLocale(null);
  vi.unstubAllGlobals();
});

const row = { id: 'm1', name: 'box', online: true, main: false } as unknown as IMachineRow;

const Page = () => {
  const checks = useMachineChecks('m1' as MachineId);
  return (
    <HostDetailPage
      row={row}
      agents={[]}
      checks={checks.checks}
      checksView={
        <ChecksGroup
          checks={checks.checks}
          fixing={checks.fixing}
          onCopy={checks.copy}
          onFix={(id) => void checks.fix(id)}
        />
      }
      moveCard={null}
      busyMain={false}
      onBack={vi.fn()}
      onMakeMain={vi.fn()}
      onOpenAgent={vi.fn()}
      onFixAll={() => void checks.fixAll()}
      onInstallItem={(id) => void checks.fix(id)}
    />
  );
};

describe('the installation’s own checks on the page of a machine', () => {
  it('shows them in the language of the page, in both lists, whatever they are called', async () => {
    pinLocale('ru');
    render(<Page />);
    expect(await screen.findAllByText('Прокси компании')).toHaveLength(2);
    expect(screen.getAllByRole('button', { name: 'Подключить' })).toHaveLength(2);
    // Said in English only: better than nothing.
    expect(screen.getAllByText('Claude does not answer without it')).toHaveLength(2);
    expect(screen.getAllByText('Нет звука')).toHaveLength(2);
    expect(screen.getByRole('button', { name: 'Поставить' })).toBeTruthy();
  });

  it('keeps the page’s own words of a built-in check the installation said nothing of in this language', async () => {
    pinLocale('en');
    render(<Page />);
    expect(await screen.findByText('No ffmpeg')).toBeTruthy();
    expect(screen.queryByText('Нет звука')).toBeNull();
  });

  it('«Fix all» leaves them out of its count and sends nothing for them', async () => {
    pinLocale('en');
    render(<Page />);
    await screen.findAllByText('Company proxy');
    fireEvent.click(screen.getByRole('button', { name: /all.*1|1.*all/i }));
    await waitFor(() => expect(posted).toHaveLength(1));
    await waitFor(() => expect(screen.getAllByRole('button', { name: 'Connect' })[0]).toBeTruthy());
    expect(posted).toEqual([{ id: 'local_bin_path' }]);
  });

  it('its own button says that it was pressed, in either list', async () => {
    pinLocale('en');
    render(<Page />);
    const buttons = await screen.findAllByRole('button', { name: 'Connect' });
    for (const [i, button] of buttons.entries()) {
      fireEvent.click(button);
      await waitFor(() => expect(posted).toHaveLength(i + 1));
      await waitFor(() => expect((buttons[0] as HTMLButtonElement).disabled).toBe(false));
    }
    expect(posted).toEqual(buttons.map(() => ({ id: 'custom:claude-proxy', explicit: true })));
  });

  it('says what the machine said of a fix that failed', async () => {
    pinLocale('en');
    answerOfFix = () => Response.json({ error: 'the store is closed' }, { status: 500 });
    render(<Page />);
    fireEvent.click((await screen.findAllByRole('button', { name: 'Connect' }))[0]);
    await waitFor(() => expect(toast).toHaveBeenCalledWith('the store is closed', { tone: 'error' }));
  });
});
