// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import { useAnswer } from '../hx/screens/analytics/store';
import { createOrgApi, type OrgApi } from './api';
import type { AnalyticsQuery } from './api/analytics';
import { useOrg } from './context';
import { OrgRoutes } from './routes';
import type { ShellData } from './types';

vi.mock('./api', () => ({ createOrgApi: vi.fn() }));
vi.mock('../hx', () => ({ default: () => <SpendPanel /> }));

const query: AnalyticsQuery = {
  period: { from: '2026-03-01', to: '2026-03-07' },
  compare: { from: '2026-02-22', to: '2026-02-28' },
};

const SpendPanel = () => {
  const { api, base } = useOrg();
  const result = useAnswer(
    base,
    () => api.spendBy(query, 'model'),
    () => undefined,
  );
  return (
    <>
      <p>{result.data?.[0]?.label}</p>
      <button onClick={result.reload}>Refresh</button>
    </>
  );
};

const deferred = <T,>() => {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => (resolve = done));
  return { promise, resolve };
};

afterEach(cleanup);

it('waits for the selected tenant before loading spend and isolates outstanding shell reads', async () => {
  const tenants = ['alpha', 'beta', 'gamma'].map((slug) => ({ id: slug, slug, name: slug }));
  const shell = { tenants } as ShellData;
  const betaReady = deferred<void>();
  const gammaReady = deferred<void>();
  const reads: string[] = [];
  vi.mocked(createOrgApi).mockImplementation(() => {
    let loaded = '';
    return {
      shell: async (_org: string, slug: string) => {
        if (slug === 'beta') await betaReady.promise;
        if (slug === 'gamma') await gammaReady.promise;
        loaded = slug;
        return shell;
      },
      spendBy: async () => {
        reads.push(loaded);
        return [{ label: loaded }];
      },
    } as unknown as OrgApi;
  });
  const page = (scope: string) => <OrgRoutes org="example" scope={scope} section="analytics" />;
  const { rerender } = render(page('alpha'));
  await screen.findByText('alpha');
  rerender(page('beta'));
  expect(screen.queryByText('alpha')).toBeNull();
  expect(reads).toEqual(['alpha']);
  rerender(page('gamma'));
  await act(async () => gammaReady.resolve());
  await screen.findByText('gamma');
  await act(async () => betaReady.resolve());
  await act(async () => fireEvent.click(screen.getByRole('button', { name: 'Refresh' })));
  expect(reads).toEqual(['alpha', 'gamma', 'gamma']);
  expect(screen.getByText('gamma')).toBeDefined();
});
