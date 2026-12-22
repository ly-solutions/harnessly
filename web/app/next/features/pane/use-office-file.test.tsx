// @vitest-environment jsdom
// an edit that did not reach the disk is not lost: it goes again when the machine answers, and the disk is not read over it.
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

const config = vi.hoisted(() => ({ centralUploads: false, platformApi: '/api/acme' }));
vi.mock('@/platform/config', () => ({ appConfig: () => config, platformApi: () => config.platformApi }));

vi.mock('@/next/offline/client', () => ({ copyWriter: () => null }));

import { FAULT } from '@/next/features/pane/file-fault';
import { SAVE } from '@/next/features/pane/file-save-state';
import { FILE_LOOK_MS } from '@/next/features/pane/use-file-changes';
import { useOfficeFile, type IOfficeKind } from '@/next/features/pane/use-office-file';

interface IBook {
  text: string;
}
const BOOK: IOfficeKind<IBook, string> = {
  read: (bytes) => ({ text: new TextDecoder().decode(bytes) }),
  write: (book) => new TextEncoder().encode(book.text),
  snapshot: (book) => book.text,
  merge: (_, mine, theirs) => {
    theirs.text = `${theirs.text}+${mine.text}`;
    return true;
  },
};

const disk = { text: 'old', rev: 1, down: false, status: 200 };
const answer = async (url: string, init: RequestInit = {}) => {
  if (disk.down) throw new TypeError('Failed to fetch');
  if (disk.status !== 200) return new Response('<html>', { status: disk.status });
  if (!url.includes('file-bytes')) return new Response(disk.text);
  if (init.method !== 'PUT') return Response.json({ revision: String(disk.rev) });
  const over = new URL(url, 'http://x').searchParams.get('revision');
  if (over !== null && over !== String(disk.rev)) return Response.json({}, { status: 409 });
  disk.text = new TextDecoder().decode(init.body as Uint8Array);
  disk.rev += 1;
  return Response.json({ revision: String(disk.rev) });
};

const open = async () => {
  const view = renderHook(() =>
    useOfficeFile({
      machine: 'm-1' as never,
      conv: 'c-1' as never,
      path: '/w/a.docx',
      src: '/show',
      kind: BOOK,
    }),
  );
  await act(() => vi.advanceTimersByTimeAsync(0));
  return view;
};
const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

beforeEach(() => {
  Object.assign(disk, { text: 'old', rev: 1, down: false, status: 200 });
  vi.useFakeTimers();
  vi.stubGlobal('fetch', vi.fn(answer));
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it('names why the file did not open', async () => {
  disk.down = true;
  expect((await open()).result.current.failed).toBe(FAULT.link);
  cleanup();
  Object.assign(disk, { down: false, status: 502 });
  expect((await open()).result.current.failed).toBe(FAULT.machine);
  cleanup();
  Object.assign(disk, { status: 200, text: '' });
  expect((await open()).result.current.failed).toBe(FAULT.empty);
});

it('saves an edit made while the link was down once it is back, on top of what the agent wrote meanwhile', async () => {
  const { result } = await open();
  expect(result.current.book?.text).toBe('old');
  disk.down = true;
  if (result.current.book) result.current.book.text = 'mine';
  act(() => result.current.touch());
  await pass(1000);
  expect(result.current.save).toBe(SAVE.failed);
  Object.assign(disk, { down: false, text: 'agent', rev: 5 });
  await pass(FILE_LOOK_MS);
  expect(disk.text).toBe('agent+mine');
  expect(result.current.save).toBe(SAVE.saved);
});

it('sends such an edit on the way out too', async () => {
  const { result, unmount } = await open();
  disk.down = true;
  if (result.current.book) result.current.book.text = 'mine';
  act(() => result.current.touch());
  await pass(1000);
  disk.down = false;
  unmount();
  await pass(0);
  expect(disk.text).toBe('mine');
});
