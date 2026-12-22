// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import { HostsListPage, type IHostsListPageProps } from '@/next/features/settings/hosts-page';
import { pinLocale } from '@/next/i18n';

beforeAll(() => {
  pinLocale('en');
  window.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  })) as unknown as typeof window.matchMedia;
});
vi.mock('@/next/features/settings/folders-group', () => ({ default: () => null }));
afterEach(cleanup);

const props = (over: Partial<IHostsListPageProps> = {}): IHostsListPageProps => ({
  rows: [],
  busy: new Set(),
  hubUrl: null,
  thisComputer: null,
  peers: null,
  marks: {},
  idleStop: null,
  limitContinue: null,
  restartContinue: null,
  autoTitles: 'on',
  nextPrompt: 'everywhere',
  delegation: null,
  onOpenHost: vi.fn(),
  onMakeMain: vi.fn(),
  onIdleStop: vi.fn(),
  onLimitContinue: vi.fn(),
  onRestartContinue: vi.fn(),
  onAutoTitles: vi.fn(),
  onNextPrompt: vi.fn(),
  onDelegation: vi.fn(),
  ...over,
});

describe('titles and hints on the page of the machines', () => {
  it('are turned off and narrowed from their rows', () => {
    const onAutoTitles = vi.fn();
    const onNextPrompt = vi.fn();
    render(<HostsListPage {...props({ onAutoTitles, onNextPrompt })} />);
    fireEvent.click(screen.getByRole('switch', { name: /Name chats automatically/ }));
    expect(onAutoTitles).toHaveBeenCalledWith(false);
    fireEvent.click(screen.getByText('From the agent'));
    expect(onNextPrompt).toHaveBeenCalledWith('native');
  });

  it('are not shown for a runtime that has neither', () => {
    render(<HostsListPage {...props({ autoTitles: null, nextPrompt: null })} />);
    expect(screen.queryByText('Name chats automatically')).toBeNull();
    expect(screen.queryByText('Hint of the next message')).toBeNull();
  });
});
