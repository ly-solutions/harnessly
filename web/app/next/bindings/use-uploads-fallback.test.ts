// @vitest-environment jsdom
// the hub's store refused every picture (its S3 key was revoked) and the chat could take none. A machine that
// is on takes the file itself when the hub cannot.
import { act, renderHook, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

const keepInHub = vi.fn();
const uploadFile = vi.fn();
vi.mock('@/next/commands/uploads', async (orig) => ({
  ...(await orig<typeof import('@/next/commands/uploads')>()),
  keepInHub: (...a: unknown[]) => keepInHub(...a),
  uploadFile: (...a: unknown[]) => uploadFile(...a),
}));
vi.mock('@/platform/config', async (orig) => {
  const real = await orig<typeof import('@/platform/config')>();
  return { ...real, appConfig: () => ({ ...real.appConfig(), centralUploads: true }) };
});
vi.mock('@/next/stores/connection', async (orig) => {
  const real = await orig<typeof import('@/next/stores/connection')>();
  return { ...real, connectionStore: { ...real.connectionStore, get: () => ({ k: 'live' }) } };
});

import { useUploads } from '@/next/bindings/use-uploads';
import { UPLOAD_FAILURE } from '@/next/commands/uploads';
import { flush } from '@/next/core/store';
import { netStore } from '@/next/offline/net';
import type { MachineId } from '@/next/protocol/v2';

const machine = 'm-1' as MachineId;
const picture = () => new File([new Uint8Array([7, 7])], 'shot.png', { type: 'image/png' });
const ref = { id: 'up_X', name: 'shot.png', kind: 'image', mime: 'image/png' };

describe('a chat picture the hub refuses', () => {
  it('goes to the machine that is on', async () => {
    keepInHub.mockResolvedValue({ ok: false, code: UPLOAD_FAILURE.http });
    uploadFile.mockResolvedValue({ ok: true, ref });
    const { result } = renderHook(() => useUploads(machine, 'design:fallback-1', [], true));
    act(() => result.current.onFiles([picture()]));
    await waitFor(() => expect(uploadFile).toHaveBeenCalledTimes(1), { timeout: 5000 });
    expect(keepInHub).toHaveBeenCalledTimes(1);
  });

  it('is not sent twice when the person cancelled it', async () => {
    keepInHub.mockReset().mockResolvedValue({ ok: false, code: UPLOAD_FAILURE.aborted });
    uploadFile.mockReset();
    const { result } = renderHook(() => useUploads(machine, 'design:fallback-2', [], true));
    act(() => result.current.onFiles([picture()]));
    await waitFor(() => expect(keepInHub).toHaveBeenCalledTimes(1), { timeout: 5000 });
    await new Promise((r) => setTimeout(r, 50));
    expect(uploadFile).not.toHaveBeenCalled();
  });
});

it('reuses the digest of the original Blob for the hub upload and a retry', async () => {
  const { hashBlob } = await import('@/next/commands/hash-blob');
  const { createHash } = await import('node:crypto');
  const file = new File([new Uint8Array(2 * 1024 * 1024 + 1)], 'large.bin');
  const sha = createHash('sha256').update(new Uint8Array(file.size)).digest('hex');
  const wholeRead = vi.spyOn(file, 'arrayBuffer');
  const slice = vi.spyOn(file, 'slice');
  keepInHub.mockReset().mockImplementation(async (_machine, body: File, _progress, signal: AbortSignal) => {
    expect(body).toBe(file);
    expect(await hashBlob(body, signal)).toBe(sha);
    return { ok: false, code: UPLOAD_FAILURE.tooLarge };
  });

  const { result } = renderHook(() => useUploads(machine, 'design:hash-retry', [], true));
  act(() => result.current.onFiles([file]));
  await waitFor(() => expect(result.current.attachments[0]?.status).toBe('error'));
  act(() => result.current.onRetry(result.current.attachments[0].id));
  await waitFor(() => expect(result.current.attachments[0]?.status).toBe('error'));

  expect(keepInHub).toHaveBeenCalledTimes(2);
  expect(wholeRead).not.toHaveBeenCalled();
  expect(slice.mock.calls).toEqual([
    [0, 1048576],
    [1048576, 2097152],
    [2097152, 3145728],
  ]);
  const bytesRead = slice.mock.results.reduce((bytes, { value }) => bytes + value.size, 0);
  expect(bytesRead).toBe(file.size);
  expect(result.current.uploading).toBe(false);
});

it('a file the link failed goes again by itself once the device is online, a refused one does not', async () => {
  const back = (online: boolean) =>
    act(() => {
      netStore.set({ online, since: 0 });
      flush();
    });
  const go = async (key: 'design:back-1' | 'design:back-2', code: string) => {
    keepInHub.mockReset().mockResolvedValueOnce({ ok: false, code }).mockResolvedValue({ ok: true, ref });
    uploadFile.mockReset().mockResolvedValue({ ok: false, code });
    const { result } = renderHook(() => useUploads(machine, key, [], true));
    act(() => result.current.onFiles([picture()]));
    await waitFor(() => expect(result.current.attachments[0]?.status).toBe('error'), { timeout: 5000 });
    back(false);
    back(true);
    return result;
  };
  const lost = await go('design:back-1', UPLOAD_FAILURE.network);
  await waitFor(() => expect(lost.current.attachments).toEqual([]));
  expect(keepInHub).toHaveBeenCalledTimes(2);
  const refused = await go('design:back-2', UPLOAD_FAILURE.tooLarge);
  await new Promise((r) => setTimeout(r, 30));
  expect(refused.current.attachments[0]?.status).toBe('error');
  expect(keepInHub).toHaveBeenCalledTimes(1);
});
