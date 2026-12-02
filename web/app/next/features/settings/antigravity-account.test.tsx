// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { t } from '@/next/i18n';
import type { MachineAgent } from '@/next/protocol/v2';
import AccountsSection from './accounts-section';
import { AntigravityAccount } from './antigravity-account';

const agent: MachineAgent = {
  provider: 'antigravity',
  status: 'login-required',
  version: '1.5.21',
  models: [],
  canSwitchModel: true,
};

afterEach(cleanup);

describe('Antigravity in providers', () => {
  it('opens the machine account with its reported status', () => {
    const onOpen = vi.fn();
    render(
      <AccountsSection
        cards={[{ provider: 'antigravity', k: 'native', agent }]}
        speech={{ k: 'loading' }}
        onOpen={onOpen}
      />,
    );
    expect(screen.getByText(t('next.settings.antigravity.login-required'))).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: /Antigravity/ }));
    expect(onOpen).toHaveBeenCalledWith('antigravity');
  });

  it('shows native sign-in instructions or reported status, not a key form', () => {
    const { rerender } = render(<AntigravityAccount agent={agent} />);
    expect(screen.getByText('agy acp --login')).toBeTruthy();
    rerender(<AntigravityAccount agent={{ ...agent, status: 'missing' }} />);
    expect(screen.queryByText('agy acp --login')).toBeNull();
    expect(screen.getByText(/1\.5\.21/)).toBeTruthy();
    rerender(<AntigravityAccount agent={{ ...agent, status: 'ready' }} />);
    expect(screen.getByText(t('next.settings.antigravity.quotaUnavailable'))).toBeTruthy();
  });
});
