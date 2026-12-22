// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import ChatLogin, { loginLostTurn } from '@/next/bindings/chat-login';
import type { FeedItem } from '@/next/features/chat/types';
import type { MachineId } from '@/next/protocol/v2';

afterEach(cleanup);

const failedWith = (detail: string): FeedItem[] => [
  {
    kind: 'turn',
    key: 't1',
    turn: { id: 't1', status: 'failed', endedAt: 1, failure: { code: 'api-error', detail, retryAt: null } },
    steps: [],
  } as unknown as FeedItem,
];

describe('ChatLogin', () => {
  it("takes the bridge's own words for a lost sign-in of Antigravity, and no other failure", () => {
    expect(loginLostTurn(failedWith('Authentication required'))).not.toBeNull();
    expect(loginLostTurn(failedWith('RESOURCE_EXHAUSTED: Please retry in a moment'))).toBeNull();
    expect(loginLostTurn(failedWith('Proxy Authentication Required'))).toBeNull();
  });

  it('sees the lost sign-in behind a hook that failed after it', () => {
    const [turn] = failedWith('');
    const notice = (id: string, level: string, code: string, detail: string) => ({
      id,
      t: 'notice',
      level,
      code,
      detail,
    });
    const steps = [
      notice('e1', 'error', 'agent-notice', 'Login expired · Please run /login'),
      notice('e2', 'warn', 'hook-failed', 'Stop\nno route'),
    ];
    expect(loginLostTurn([{ ...turn, steps } as unknown as FeedItem])).not.toBeNull();
  });

  it('gives the command that signs Antigravity in and sends the message again', () => {
    const onRetry = vi.fn(() => Promise.resolve());
    render(<ChatLogin machine={'m1' as MachineId} provider="antigravity" onRetry={onRetry} />);
    expect(screen.getByRole('alert').textContent).toContain('The Antigravity sign-in has expired');
    expect(screen.getByRole('alert').textContent).toContain('agy acp --login');
    fireEvent.click(screen.getByRole('button', { name: 'Send again' }));
    expect(onRetry).toHaveBeenCalledOnce();
  });
});
