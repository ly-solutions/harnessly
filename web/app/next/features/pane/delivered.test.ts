// under a hub a file the agent handed over is saved from the hub's store by its sha256, so the card works with
// the machine off; without a store, or without the hash, from the machine as before.
import { afterEach, describe, expect, it, vi } from 'vitest';

const config = vi.hoisted(() => ({ centralUploads: true, platformApi: '/api/acme' }));
vi.mock('@/platform/config', () => ({ appConfig: () => config, platformApi: () => config.platformApi }));

import { chatPreviewUrl, downloadUrl, listZip, previewUrl, viewUrl } from '@/next/features/pane/delivered';
import { connectionStore } from '@/next/stores/connection';

const SHA = 'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad';
const file = { sha256: SHA, mime: 'application/pdf', name: 'отчёт.pdf' };

describe('a handed-over file', () => {
  afterEach(() => {
    config.centralUploads = true;
  });

  it('is saved from the hub by its hash', () => {
    const url = new URL(downloadUrl('m-1' as never, '/home/u/report.pdf', file), 'http://x');
    expect(url.pathname).toBe(`/api/acme/uploads/delivered/${SHA}`);
    expect(Object.fromEntries(url.searchParams)).toEqual({
      machine: 'm-1',
      path: '/home/u/report.pdf',
      type: 'application/pdf',
      name: 'отчёт.pdf',
      download: '1',
    });
  });

  it('is saved from the machine without a store or a hash', () => {
    const machine = '/api/acme/file-preview?download=1&path=%2Fhome%2Fu%2Freport.pdf&machine=m-1';
    expect(downloadUrl('m-1' as never, '/home/u/report.pdf', { ...file, sha256: 'nope' })).toBe(machine);
    config.centralUploads = false;
    expect(downloadUrl('m-1' as never, '/home/u/report.pdf', file)).toBe(machine);
  });

  it('is shown in the pane from the hub while the machine is not live', () => {
    connectionStore.set('m-1' as never, { k: 'live' } as never);
    expect(previewUrl('m-1' as never, '/home/u/report.pdf')).toBe(
      '/api/acme/file-preview?path=%2Fhome%2Fu%2Freport.pdf&machine=m-1',
    );
    connectionStore.set('m-1' as never, { k: 'offline' } as never);
    expect(previewUrl('m-1' as never, '/home/u/report.pdf')).toBe(
      '/api/acme/uploads/delivered/by-path?machine=m-1&path=%2Fhome%2Fu%2Freport.pdf',
    );
  });

  // a chat's file is shown through the chat, so a file of its folder opens wherever the folder lies.
  it('is shown through its chat while the machine is live', () => {
    connectionStore.set('m-1' as never, { k: 'live' } as never);
    const url = new URL(
      chatPreviewUrl('m-1' as never, 'c-1' as never, '/srv/lib/p/.media/a.mp4'),
      'http://x',
    );
    expect(url.pathname.endsWith('/conversations/c-1/download')).toBe(true);
    expect(url.searchParams.get('path')).toBe('/srv/lib/p/.media/a.mp4');
    expect(url.searchParams.get('show')).toBe('1');
    connectionStore.set('m-1' as never, { k: 'offline' } as never);
    expect(chatPreviewUrl('m-1' as never, 'c-1' as never, '/home/u/report.pdf')).toBe(
      previewUrl('m-1' as never, '/home/u/report.pdf'),
    );
  });

  it('is saved, not shown, by a new tab of a browser that cannot show it', () => {
    config.centralUploads = false;
    const at = (name: string) => new URL(viewUrl('m-1' as never, `/w/${name}`), 'http://x').searchParams;
    for (const name of ['a.zip', 'a.docx', 'a.txt']) expect(at(name).get('download')).toBe('1');
    for (const name of ['a.pdf', 'a.png', 'a.html']) expect(at(name).get('download')).toBeNull();
  });
});

describe('an archive', () => {
  afterEach(() => vi.unstubAllGlobals());
  const list = { entries: [{ name: 'a b.txt', size: 1, directory: false }], truncated: false };
  const open = (chat: () => Response) => {
    const fetch = vi.fn(async (url: string) =>
      url.includes('/file-preview') ? Response.json({ error: 'no' }, { status: 403 }) : chat(),
    );
    vi.stubGlobal('fetch', fetch);
    return listZip('m-1' as never, 'c-1' as never, '/srv/lib/p/a.zip');
  };

  it('of a chat folder outside the places is read and saved from through the chat', async () => {
    const got = await open(() => Response.json(list));
    expect(got.entries).toEqual(list.entries);
    const href = new URL(got.hrefOf('a b.txt'), 'http://x');
    expect(href.pathname.endsWith('/conversations/c-1/download')).toBe(true);
    expect(href.searchParams.get('zip')).toBe('entry');
    expect(href.searchParams.get('name')).toBe('a b.txt');
  });

  it('stays refused by a runtime that answers the chat route with the archive itself', async () => {
    const whole = () => new Response('PK', { headers: { 'content-type': 'application/octet-stream' } });
    await expect(open(whole)).rejects.toMatchObject({ fault: 'denied' });
  });
});
