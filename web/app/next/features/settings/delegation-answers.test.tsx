// @vitest-environment jsdom
// Who answers the cards of a delegated chat: the person unless they chose otherwise, and the choice keeps the rest.
import { cleanup, fireEvent, render, within } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { HostsListPage, type IHostsListPageProps } from '@/next/features/settings/hosts-page';

afterEach(cleanup);

const nothing = vi.fn();
const props = (over: Partial<IHostsListPageProps>): IHostsListPageProps =>
  ({
    rows: [],
    failed: null,
    busy: new Set<string>(),
    hubUrl: null,
    marks: {},
    idleStop: null,
    limitContinue: null,
    restartContinue: null,
    delegation: { maxChildren: 3, anyChat: false },
    onOpenHost: nothing,
    onMakeMain: nothing,
    onIdleStop: nothing,
    onLimitContinue: nothing,
    onRestartContinue: nothing,
    onDelegation: nothing,
    ...over,
  }) as unknown as IHostsListPageProps;

it('is the person by default and may be the chat above', () => {
  const onDelegation = vi.fn();
  const { getByRole } = render(<HostsListPage {...props({ onDelegation })} />);
  const row = within(getByRole('radiogroup', { name: 'Who answers a delegated chat' }));
  expect(row.getByRole('radio', { name: 'Only me' }).getAttribute('aria-checked')).toBe('true');
  fireEvent.click(row.getByRole('radio', { name: 'Its parent chat too' }));
  expect(onDelegation).toHaveBeenCalledWith({ maxChildren: 3, anyChat: false, answers: 'parent' });
});
