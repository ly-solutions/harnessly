// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import usePushBridge from '@/hooks/use-push-bridge';
import { enablePush, preparePush, refreshPushState, usePushStore } from '@/hooks/use-web-push';
import { useTabNoticeCount } from '@/next/bindings/notices';
import { showSystem } from '@/next/features/notifications/ping';
import { nativeShell, resetNativeShell } from '@/next/lib/native/native';
import { requestPushEnable } from '@/next/stores/push-offer';

vi.mock('@/lib/app-path', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/app-path')>()),
  homeFetch: vi.fn(async () => new Response(null, { status: 204 })),
}));

vi.mock('@/hooks/use-web-push', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/hooks/use-web-push')>()),
  preparePush: vi.fn(async () => undefined),
  refreshPushState: vi.fn(async () => 'off'),
  enablePush: vi.fn(async () => ({ state: 'on' })),
}));

describe('push setup', () => {
  const page = window as { harnessly?: unknown };

  beforeEach(() => {
    resetNativeShell();
    usePushStore.setState({ state: 'unknown', busy: false });
    vi.clearAllMocks();
  });

  afterEach(() => {
    cleanup();
    delete page.harnessly;
    resetNativeShell();
  });

  it('uses the Mac notification and badge capabilities without starting web push', async () => {
    const call = vi.fn(async () => true);
    page.harnessly = {
      ready: async () => ({
        protocol: 2,
        shell: { kind: 'tauri', version: '0.3.61', os: 'macos', arch: 'aarch64' },
        methods: ['notify.show.v2', 'dock.badge'],
        events: ['notify.open'],
      }),
      call,
      on: () => () => {},
    };
    renderHook(() => {
      usePushBridge();
      useTabNoticeCount(3);
    });
    await act(async () => {
      await nativeShell();
      await showSystem({
        key: 'finished',
        title: 'Build',
        text: 'Finished',
        url: '/c/tab-build',
        chat: 'tab-build',
        onClick: () => {},
      });
      expect(await requestPushEnable()).toEqual({ state: 'unsupported' });
    });
    expect(refreshPushState).not.toHaveBeenCalled();
    expect(preparePush).not.toHaveBeenCalled();
    expect(enablePush).not.toHaveBeenCalled();
    expect(call).toHaveBeenCalledWith('dock.badge', { count: 3 });
    expect(call).toHaveBeenCalledWith('notify.show.v2', {
      title: 'Build',
      body: 'Finished',
      chat: 'tab-build',
      url: '',
    });
  });

  it('leaves notifications to the Electron desktop app on Linux without starting web push', async () => {
    page.harnessly = {
      ready: async () => ({
        protocol: 2,
        shell: { kind: 'electron', version: '2.0.0-beta.1', os: 'linux', arch: 'x64' },
        methods: ['notify.show.v2'],
        events: ['notify.open'],
      }),
      call: vi.fn(async () => true),
      on: () => () => {},
    };
    renderHook(usePushBridge);
    await act(async () => {
      await nativeShell();
      expect(await requestPushEnable()).toEqual({ state: 'unsupported' });
    });
    expect(refreshPushState).not.toHaveBeenCalled();
    expect(preparePush).not.toHaveBeenCalled();
    expect(enablePush).not.toHaveBeenCalled();
  });

  it('still prepares web push in the browser', async () => {
    renderHook(usePushBridge);
    await act(async () => {
      await nativeShell();
    });
    expect(refreshPushState).toHaveBeenCalledOnce();
    expect(preparePush).toHaveBeenCalledOnce();
    expect(await requestPushEnable()).toEqual({ state: 'on' });
  });
});
