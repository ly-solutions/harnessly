// @vitest-environment jsdom
import { cleanup, renderHook } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { setDataSaver } from '@/next/core/net/data-saver';
import { resetSettingsBundlesForTest, useSettingsBundle } from '@/next/stores/settings-bundle';
import { useAgentSettings } from './settings-data';

afterEach(() => {
  cleanup();
  setDataSaver(false);
  resetSettingsBundlesForTest();
  vi.restoreAllMocks();
});

it('a closed command palette in data saver does not fetch diagnostics but Settings still does', () => {
  const fetcher = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(null, { status: 404 }));
  setDataSaver(true);
  renderHook(() => useAgentSettings('m1', 'claude', false));
  expect(fetcher).not.toHaveBeenCalled();
  renderHook(() => useSettingsBundle('m1'));
  expect(fetcher).toHaveBeenCalledTimes(1);
  expect(fetcher.mock.calls[0][0]).toContain('/settings/bundle?machine=m1');
});
