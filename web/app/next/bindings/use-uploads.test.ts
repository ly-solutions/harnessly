// @vitest-environment jsdom
// a picture pasted twice (or by two fields of one draft) is attached once; a message sends each file once.
import { act, renderHook, waitFor as waitForOnce } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

const toast = vi.fn();
vi.mock('@/next/ui/toast', () => ({ toast: (...args: unknown[]) => toast(...args) }));

import { distinctRefs, useUploads } from '@/next/bindings/use-uploads';
import { t } from '@/next/i18n';
import type { AttachmentRef } from '@/next/protocol/v2';
import type { DraftKey } from '@/next/stores/drafts';
import { forgetReads } from '@/next/stores/kept-reads';

const picture = (bytes: number[], name: string) =>
  new File([new Uint8Array(bytes)], name, { type: 'image/png' });
let n = 0;
// No machine: the rows stand with their reason and nothing uploads, which is all these tests need.
const draft = (): DraftKey => `design:paste-${(n += 1)}`;

// The files are told apart by a hash of their bytes, which is async: a loaded CI runner takes longer than the default
// second of waitFor (GitHub ci / web, 21.11).
const waitFor = (check: () => void) => waitForOnce(check, { timeout: 5000 });

afterEach(() => {
  toast.mockReset();
  vi.unstubAllGlobals();
});

describe('the files of one message', () => {
  it('does not withdraw a later upload on a delayed acknowledgement but forgets it on sign-out', async () => {
    const key = draft();
    const { result } = renderHook(() => useUploads(null, key, []));
    const previous = result.current.reset;
    act(() => result.current.onFiles([picture([9], 'later.png')]));
    await waitFor(() => expect(result.current.attachments[0]?.status).toBe('error'));
    act(previous);
    expect(result.current.attachments[0]?.name).toBe('later.png');
    act(() => forgetReads());
    await waitFor(() => expect(result.current.attachments).toHaveLength(0));
  });
  it('shows the image and its size before hashing, and cancels the worker on removal', async () => {
    const terminate = vi.fn();
    const postMessage = vi.fn();
    vi.stubGlobal(
      'Worker',
      class {
        terminate = terminate;
        postMessage = postMessage;
      },
    );
    const createObjectURL = vi.fn(() => 'blob:preview');
    const revokeObjectURL = vi.fn();
    vi.stubGlobal(
      'URL',
      class extends URL {
        static createObjectURL = createObjectURL;
        static revokeObjectURL = revokeObjectURL;
      },
    );
    const key = draft();
    const { result } = renderHook(() => useUploads(null, key, []));
    const otherField = renderHook(() => useUploads(null, key, []));
    const file = picture([1, 2, 3], 'pending.png');
    act(() => result.current.onFiles([file]));
    expect(result.current.attachments).toMatchObject([
      { name: file.name, size: 3, preview: 'blob:preview', status: 'uploading' },
    ]);
    expect(otherField.result.current.uploading).toBe(true);
    await waitFor(() => expect(postMessage).toHaveBeenCalledExactlyOnceWith(file));
    act(() => otherField.result.current.onRemove(result.current.attachments[0].id));
    expect(terminate).toHaveBeenCalledOnce();
    expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith('blob:preview');
    await waitFor(() => expect(result.current.uploading).toBe(false));
    expect(result.current.attachments).toEqual([]);
  });

  it('take the same picture once, however often it comes, and say so', async () => {
    const key = draft();
    const { result } = renderHook(() => useUploads(null, key, []));
    act(() => {
      result.current.onFiles([picture([1, 2, 3], 'shot.png')]);
      result.current.onFiles([picture([1, 2, 3], 'shot.png')]);
    });
    await waitFor(() => expect(toast).toHaveBeenCalledWith(t('next.upload.already')));
    await waitFor(() => expect(result.current.attachments.map((a) => a.name)).toEqual(['shot.png']));
  });

  it('take two different pictures', async () => {
    const key = draft();
    const { result } = renderHook(() => useUploads(null, key, []));
    act(() => result.current.onFiles([picture([1], 'a.png'), picture([2], 'b.png')]));
    await waitFor(() => expect(result.current.attachments.map((a) => a.status)).toEqual(['error', 'error']));
    expect(toast).not.toHaveBeenCalled();
  });

  it('are one for two fields of the same draft (Sinopia: the folded field and the open chat)', async () => {
    const key = draft();
    const island = renderHook(() => useUploads(null, key, []));
    const chat = renderHook(() => useUploads(null, key, []));
    act(() => island.result.current.onFiles([picture([4, 4], 'a.png')]));
    await waitFor(() => expect(island.result.current.attachments[0]?.status).toBe('error'));
    act(() => chat.result.current.onFiles([picture([4, 4], 'a.png')]));
    await waitFor(() => expect(toast).toHaveBeenCalledTimes(1));
    await waitFor(() => {
      expect(chat.result.current.attachments).toHaveLength(1);
      expect(chat.result.current.attachments).toEqual(island.result.current.attachments);
    });
  });

  it('take a picture again once it was removed', async () => {
    const key = draft();
    const { result } = renderHook(() => useUploads(null, key, []));
    act(() => result.current.onFiles([picture([5], 'a.png')]));
    await waitFor(() => expect(result.current.attachments[0]?.status).toBe('error'));
    act(() => result.current.onRemove(result.current.attachments[0].id));
    act(() => result.current.onFiles([picture([5], 'a.png')]));
    await waitFor(() => expect(result.current.attachments[0]?.status).toBe('error'));
    expect(toast).not.toHaveBeenCalled();
  });
});

describe('what a message sends', () => {
  const ref = (id: string): AttachmentRef => ({ id, name: `${id}.png`, kind: 'image', mime: 'image/png' });

  it('is each file once: by id and by what it holds', () => {
    const contents = new Map([
      ['a', 'sha-1'],
      ['b', 'sha-1'],
      ['c', 'sha-2'],
    ]);
    expect(
      distinctRefs([ref('a'), ref('a'), ref('b'), ref('c'), ref('d')], contents).map((r) => r.id),
    ).toEqual(['a', 'c', 'd']);
  });
});
