import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  getSettingsBundle,
  parseSettingsBundle,
  patchBundle,
  prefetchSettingsBundle,
  resetSettingsBundlesForTest,
} from '@/next/stores/settings-bundle';
import { forgetReads } from '@/next/stores/kept-reads';

afterEach(() => {
  resetSettingsBundlesForTest();
  forgetReads();
  vi.restoreAllMocks();
});

describe('settings-bundle store', () => {
  it('parses a hub settings bundle and keeps valid slices while tolerating partial payloads', () => {
    const parsed = parseSettingsBundle('m1', {
      machineId: 'm1',
      updatedAt: 1700000000000,
      extProviders: {
        providers: [
          {
            id: 'kimi-code',
            name: 'Kimi Code',
            baseUrl: 'https://api.kimi.example/v1',
            host: 'api.kimi.example',
            api: 'anthropic',
            preset: 'kimi-code',
            hasKey: true,
            models: [{ id: 'kimi-k2', label: 'Kimi K2' }],
            group: 'kimi-code',
            isDefault: true,
            managed: false,
            env: [],
            proxy: '',
          },
        ],
        presets: [],
        accounts: true,
        launch: true,
      },
      checks: {
        checks: [{ id: 'git', ok: true, title: 'Git', detail: '2.45', fix_command: '', fixable: false }],
      },
      designEngine: { source: 'own', release: null, chrome: true, ffmpeg: true, fetch: '' },
    });

    expect(parsed).not.toBeNull();
    expect(parsed?.extProviders?.providers).toHaveLength(1);
    expect(parsed?.extProviders?.providers[0]?.id).toBe('kimi-code');
    expect(parsed?.checks?.[0]?.id).toBe('git');
    expect(parsed?.designEngine?.chrome).toBe(true);
  });

  it('hydrates from GET /api/v2/settings/bundle and allows instant write-through patches', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(
        JSON.stringify({
          machineId: 'm2',
          updatedAt: 42,
          extProviders: {
            providers: [
              {
                id: 'qwen-cloud',
                name: 'Qwen Cloud',
                baseUrl: 'https://dash.example/v1',
                host: 'dash.example',
                api: 'openai',
                preset: 'qwen',
                hasKey: true,
                models: [],
                group: 'qwen',
                isDefault: true,
                managed: false,
                env: [],
                proxy: '',
              },
            ],
            presets: [],
            accounts: true,
            launch: false,
          },
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );

    const got = await prefetchSettingsBundle('m2', { force: true });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(got?.extProviders?.providers[0]?.name).toBe('Qwen Cloud');
    expect(getSettingsBundle('m2')?.extProviders?.providers[0]?.id).toBe('qwen-cloud');

    patchBundle('m2', {
      extProviders: {
        providers: [],
        presets: [],
        accounts: true,
        launch: false,
      },
    });
    expect(getSettingsBundle('m2')?.extProviders?.providers).toHaveLength(0);
  });
});
