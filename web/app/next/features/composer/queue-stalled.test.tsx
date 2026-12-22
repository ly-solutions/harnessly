// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import Queue from '@/next/features/composer/queue';
import type { QueueRow } from '@/next/features/composer/types';
import type { LaunchFailure, Provider } from '@/next/protocol/v2';

afterEach(cleanup);

const show = (rows: QueueRow[], onRetry = vi.fn(() => Promise.resolve())) =>
  render(
    <Queue
      rows={rows}
      paused={null}
      waitingLimit={false}
      onEdit={vi.fn()}
      onRemove={vi.fn()}
      onResume={vi.fn()}
      onRetry={onRetry}
    />,
  );

describe('Queue row of a message the agent did not take', () => {
  it('a stalled message says it did not reach the agent and offers Retry and the bin, never a spinner', () => {
    const onRetry = vi.fn(() => Promise.resolve());
    show(
      [
        {
          clientId: 'c1',
          text: 'как дела',
          attachments: [],
          state: { k: 'queued', position: 1, reason: 'stalled' },
        },
      ],
      onRetry,
    );
    expect(screen.getByText("didn't go through")).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Remove from the queue' })).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Edit' })).toBeNull();
    expect(document.querySelector('.hx-queue__row')?.getAttribute('data-st')).toBe('failed');
    fireEvent.click(screen.getByRole('button', { name: /Retry/ }));
    expect(onRetry).toHaveBeenCalledWith('c1');
  });

  it('a message the runtime did not know is back in the queue the same way', () => {
    show([
      {
        clientId: 'c2',
        text: 'И глянь логи',
        attachments: [],
        state: { k: 'failed', code: 'unconfirmed', retryable: true, at: 1 },
      },
    ]);
    expect(screen.getByText("didn't go through")).toBeTruthy();
    expect(screen.getByRole('button', { name: /Retry/ })).toBeTruthy();
  });
});

describe('Why an agent did not start', () => {
  it('is marked to be read whole, unlike a pause that names no step', () => {
    const launch = (failure: LaunchFailure) => (
      <Queue
        rows={[
          {
            clientId: 'c1',
            text: 'go',
            attachments: [],
            state: { k: 'queued', position: 1, reason: 'paused' },
          },
        ]}
        paused={{ reason: 'launch-failed', at: 1 }}
        launchFailure={failure}
        provider="antigravity"
        waitingLimit={false}
        onEdit={vi.fn()}
        onRemove={vi.fn()}
        onResume={vi.fn()}
        onRetry={vi.fn()}
      />
    );
    const { rerender } = render(launch('login-required'));
    expect(document.querySelector('.hx-queue__note[data-whole]')?.textContent).toContain('agy acp --login');
    rerender(launch('no-session'));
    expect(document.querySelector('.hx-queue__note[data-whole]')).toBeNull();
  });
});

describe('Queue row of a message another agent sent', () => {
  it('says who wrote and shows the words, not the envelope, and cannot be taken into the field', () => {
    show([
      {
        clientId: 'peer-pm_1',
        text: '<peer-message id="pm_1" person="roman" machine="dev-department" chat="Релиз хаба" ref="dev-department/tab-abc">\nпроверь миграции\n</peer-message>',
        attachments: [],
        state: { k: 'queued', position: 2, reason: 'agent-busy' },
      },
    ]);
    expect(screen.getByText('проверь миграции')).toBeTruthy();
    expect(screen.getByText('dev-department · Релиз хаба')).toBeTruthy();
    expect(document.querySelector('.hx-queue__row')?.textContent).not.toContain('peer-message');
    expect(screen.queryByRole('button', { name: 'Edit' })).toBeNull();
    expect(screen.getByRole('button', { name: 'Remove from the queue' })).toBeTruthy();
  });
});

describe('Queue held by a launch that failed', () => {
  const held: QueueRow[] = [
    { clientId: 'c1', text: 'hello', attachments: [], state: { k: 'queued', position: 1, reason: 'paused' } },
  ];
  const launch = (launchFailure: LaunchFailure, provider: Provider, onInstall?: () => Promise<boolean>) =>
    render(
      <Queue
        rows={held}
        paused={{ reason: 'launch-failed', at: 1 }}
        launchFailure={launchFailure}
        provider={provider}
        waitingLimit={false}
        onRemove={vi.fn()}
        onResume={vi.fn()}
        onRetry={vi.fn()}
        onInstall={onInstall}
      />,
    );

  it('names a program that is not installed and installs it with one press', async () => {
    const onInstall = vi.fn(() => Promise.resolve(true));
    launch('cli-missing', 'codex', onInstall);
    expect(screen.getByText('Codex is not installed on this machine')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Install' }));
    await waitFor(() => expect(onInstall).toHaveBeenCalledTimes(1));
  });

  it('names a sign-in that is missing with the command that makes it, and offers no install', () => {
    launch('login-required', 'antigravity', () => Promise.resolve(true));
    expect(
      screen.getByText('Sign in to Antigravity on this machine: run agy acp --login in its terminal'),
    ).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Install' })).toBeNull();
    expect(screen.getByRole('button', { name: /Continue sending/ })).toBeTruthy();
  });

  it('sends the person to the terminal of an agent that closed at the start', () => {
    launch('exited', 'claude');
    expect(screen.getByText(/closed right after the start/)).toBeTruthy();
  });

  it('claims no cause it does not know', () => {
    launch('no-session', 'claude', () => Promise.resolve(true));
    expect(screen.getByText('the agent did not start')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Install' })).toBeNull();
  });
});
