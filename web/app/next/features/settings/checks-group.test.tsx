// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import { pinLocale, t } from '@/next/i18n';
import ChecksGroup from '@/next/features/settings/checks-group';
import {
  KNOWN_CHECKS,
  readChecks,
  shortCheckSub,
  type IMachineCheck,
} from '@/next/features/settings/machine-checks';

beforeAll(() => pinLocale('en'));
afterEach(cleanup);

const check = (over: Partial<IMachineCheck>): IMachineCheck => ({
  id: 'tmux',
  ok: true,
  title: 'tmux',
  detail: '',
  fixCommand: '',
  fixable: false,
  ...over,
});

// The runtime names a check, the page has the words: a new one without them would show its raw title.
describe('the words of the installation checks', () => {
  afterEach(() => pinLocale('en'));
  it.each(['installation_peers_off', 'installation_setup_off', 'installation_deviation'])('%s', (id) => {
    expect(KNOWN_CHECKS).toContain(id);
    for (const key of [`next.settings.checks.${id}`, `next.settings.checks.${id}.hint`]) {
      pinLocale('en');
      const en = t(key);
      pinLocale('ru');
      const ru = t(key);
      expect(en).not.toBe(key);
      expect(en).not.toMatch(/[а-я]/);
      expect(ru).toMatch(/[а-я]/);
    }
  });
});

describe('the line under a check in the list of the machine', () => {
  afterEach(() => pinLocale('en'));
  const own = check({ id: 'custom:sec', title: 'Secret check', source: 'installation' });
  it.each([
    ['en', { ...own, ok: false }, 'Needs attention'],
    ['en', own, 'In order'],
    ['en', check({ ok: false }), 'Needs attention'],
    ['en', check({}), 'Installed'],
    ['en', check({ id: 'browser' }), 'Installed'],
    ['ru', { ...own, ok: false }, 'Требует настройки'],
    ['ru', own, 'В порядке'],
    ['en', { ...own, detail: 'connected' }, 'connected'],
    ['en', { ...own, description: 'The tunnel' }, 'The tunnel'],
    ['en', check({ id: 'browser', detail: 'Chrome/140.0.1' }), 'Chrome 140'],
  ] as const)('%s %o', (lang, c, want) => {
    pinLocale(lang);
    expect(shortCheckSub(c)).toBe(want);
  });
});

describe('ChecksGroup', () => {
  it('draws nothing while everything is in order', () => {
    const { container } = render(
      <ChecksGroup
        checks={[check({}), check({ id: 'git' })]}
        fixing={null}
        onCopy={vi.fn()}
        onFix={vi.fn()}
      />,
    );
    expect(container.textContent).toBe('');
  });

  it("words an agent's trouble with its name, and never as an alarm what is only good to know", () => {
    const { rerender, container } = render(
      <ChecksGroup
        checks={[
          check({ id: 'agent_proxy_codex', ok: false, title: 'Codex', detail: 'chatgpt.com: 407' }),
          check({ id: 'agent_login_claude', ok: true, title: 'Claude Code' }),
        ]}
        fixing={null}
        onCopy={vi.fn()}
        onFix={vi.fn()}
      />,
    );
    expect(screen.getByText('The proxy refuses Codex')).toBeTruthy();
    expect(screen.getByText('chatgpt.com: 407')).toBeTruthy();
    expect(container.textContent).not.toContain('Claude Code');
    rerender(
      <ChecksGroup
        checks={[check({ id: 'agent_cli_new_claude', title: 'Claude Code', detail: '9.0.0 > 2.1.341' })]}
        fixing={null}
        onCopy={vi.fn()}
        onFix={vi.fn()}
      />,
    );
    expect(screen.getByText('Claude Code is newer than harnessly was tested with')).toBeTruthy();
    expect(screen.getByText('Everything works. This is only good to know.')).toBeTruthy();
    expect(screen.queryByRole('button')).toBeNull();
  });

  it('shows only what is wrong, its command, and copies it', () => {
    const onCopy = vi.fn();
    render(
      <ChecksGroup
        checks={[
          check({ id: 'git' }),
          check({ id: 'ffmpeg', ok: false, fixCommand: 'sudo apt-get install -y ffmpeg' }),
        ]}
        fixing={null}
        onCopy={onCopy}
        onFix={vi.fn()}
      />,
    );
    expect(screen.queryByText('No git')).toBeNull();
    expect(screen.getByText('No ffmpeg')).toBeTruthy();
    expect(screen.getByText('sudo apt-get install -y ffmpeg')).toBeTruthy();
    expect(screen.queryByRole('button', { name: /Fix/ })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: /Copy/ }));
    expect(onCopy).toHaveBeenCalledWith('sudo apt-get install -y ffmpeg');
  });

  it('offers Fix only where the runtime can, and waits for it', () => {
    const onFix = vi.fn();
    const failing = check({ id: 'local_bin_path', ok: false, fixable: true, fixCommand: 'echo x' });
    const { rerender } = render(
      <ChecksGroup checks={[failing]} fixing={null} onCopy={vi.fn()} onFix={onFix} />,
    );
    fireEvent.click(screen.getByRole('button', { name: /Fix/ }));
    expect(onFix).toHaveBeenCalledWith('local_bin_path');
    rerender(<ChecksGroup checks={[failing]} fixing="local_bin_path" onCopy={vi.fn()} onFix={onFix} />);
    expect((screen.getByRole('button', { name: /Fix/ }) as HTMLButtonElement).disabled).toBe(true);
  });

  it('names a check it has no words for by the runtime title', () => {
    render(
      <ChecksGroup
        checks={[check({ id: 'future_check', ok: false, title: 'Something new' })]}
        fixing={null}
        onCopy={vi.fn()}
        onFix={vi.fn()}
      />,
    );
    expect(screen.getByText('Something new')).toBeTruthy();
  });
});

describe('readChecks', () => {
  it('reads the runtime answer and drops what does not hold together', () => {
    expect(
      readChecks({ checks: [{ id: 'git', ok: false, fix_command: 'x', fixable: true }, { id: 1 }] }),
    ).toEqual([{ id: 'git', ok: false, title: 'git', detail: '', fixCommand: 'x', fixable: true }]);
    expect(readChecks({})).toBeNull();
  });

  it('reads the words of the installation, and what is no text is none', () => {
    const [got] =
      readChecks({
        checks: [
          {
            id: 'custom:vpn',
            ok: true,
            source: 'installation',
            description: 'D',
            button: 1,
            texts: { title: { en: 'T', ru: 7 }, description: 'x', button: { en: '' } },
          },
        ],
      }) ?? [];
    expect(got).toMatchObject({ source: 'installation', description: 'D', texts: { title: { en: 'T' } } });
    expect(got).not.toHaveProperty('button');
    expect(Object.keys(got.texts ?? {})).toEqual(['title']);
  });
});
