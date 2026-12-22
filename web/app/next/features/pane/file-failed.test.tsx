// @vitest-environment jsdom
// a file that did not open says why in words, offers what can help, and opens by itself once it can.
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const config = vi.hoisted(() => ({ centralUploads: false, platformApi: '/api/acme' }));
vi.mock('@/platform/config', () => ({ appConfig: () => config, platformApi: () => config.platformApi }));

import { pinLocale } from '@/next/i18n';
import FileFailed from '@/next/features/pane/file-failed';
import {
  askFile,
  FAULT,
  faultAt,
  faultOf,
  faultOfStatus,
  type TFileFault,
} from '@/next/features/pane/file-fault';
import { FILE_LOOK_MS } from '@/next/features/pane/use-file-changes';

const TITLE = 'The document did not open.';
const revision = (value: string) => Response.json({ revision: value, size: 1 });

const open = (fault: TFileFault) => {
  const onRetry = vi.fn();
  render(
    <FileFailed
      machine={'m-1' as never}
      conv={'c-1' as never}
      path="/w/a.docx"
      fault={fault}
      title={TITLE}
      saveHref="/save"
      onRetry={onRetry}
    />,
  );
  return onRetry;
};
const looks = async (times: number) => {
  for (let i = 0; i < times; i += 1) await act(() => vi.advanceTimersByTimeAsync(FILE_LOOK_MS));
};

beforeEach(() => {
  pinLocale('en');
  vi.useFakeTimers();
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('a file that did not open', () => {
  it('is named by what went wrong, never by the raw answer', async () => {
    expect([404, 403, 413, 415, 502].map(faultOfStatus)).toEqual([
      FAULT.gone,
      FAULT.denied,
      FAULT.tooBig,
      FAULT.unreadable,
      FAULT.machine,
    ]);
    expect(faultOf(new Error('invalid zip data'))).toBe(FAULT.unreadable);
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Failed to fetch')));
    await expect(askFile('/x')).rejects.toMatchObject({ fault: FAULT.link });
    expect(await faultAt('/x')).toBe(FAULT.link);
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(null, { status: 416 })));
    expect(await faultAt('/x')).toBe(FAULT.empty);
  });

  it('offers to ask again when that may help, and to save a file only the pane cannot show', () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Failed to fetch')));
    const onRetry = open(FAULT.link);
    expect(screen.getByRole('alert').textContent).toContain('No connection to the machine');
    expect(screen.queryByText('Download')).toBeNull();
    fireEvent.click(screen.getByText('Retry'));
    expect(onRetry).toHaveBeenCalledTimes(1);
    cleanup();
    open(FAULT.unreadable);
    expect(screen.getByText(TITLE)).toBeTruthy();
    expect(screen.getByText('Retry')).toBeTruthy();
    expect(screen.getByText('Download')).toBeTruthy();
    cleanup();
    open(FAULT.denied);
    expect(screen.queryByText('Retry')).toBeNull();
    expect(screen.queryByText('Download')).toBeNull();
  });

  it('opens by itself when the machine answers again', async () => {
    const fetch = vi.fn().mockRejectedValue(new TypeError('Failed to fetch'));
    vi.stubGlobal('fetch', fetch);
    const onRetry = open(FAULT.link);
    await looks(2);
    expect(onRetry).not.toHaveBeenCalled();
    fetch.mockImplementation(async () => revision('1'));
    await looks(1);
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it('opens by itself when it is written anew, and is not asked for ever while it stays as it was', async () => {
    let now = '1';
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => revision(now)),
    );
    const onRetry = open(FAULT.unreadable);
    await looks(3);
    expect(onRetry).not.toHaveBeenCalled();
    now = '2';
    await looks(2);
    expect(onRetry).toHaveBeenCalledTimes(1);
  });
});
