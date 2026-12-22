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
    rerender(<AntigravityAccount agent={{ ...agent, status: 'missing' }} usage="its limits" />);
    expect(screen.queryByText('agy acp --login')).toBeNull();
    expect(screen.getByText(/1\.5\.21/)).toBeTruthy();
    expect(screen.queryByText('its limits')).toBeNull();
    rerender(<AntigravityAccount agent={{ ...agent, status: 'ready' }} usage="its limits" />);
    expect(screen.getByText('its limits')).toBeTruthy();
  });

  it('shows an Install button when Antigravity CLI is missing and onInstall is provided', () => {
    const onInstall = vi.fn();
    render(
      <AntigravityAccount agent={{ ...agent, status: 'missing', version: null }} onInstall={onInstall} />,
    );
    const btn = screen.getByRole('button', { name: t('next.settings.install') });
    fireEvent.click(btn);
    expect(onInstall).toHaveBeenCalledTimes(1);
  });
});
