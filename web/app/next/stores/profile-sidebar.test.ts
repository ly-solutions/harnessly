import { beforeEach, describe, expect, it, vi } from 'vitest';

const net = vi.hoisted(() => ({ getPage: vi.fn(), sendBody: vi.fn() }));
vi.mock('@/next/core/net/http', () => ({ getPage: net.getPage, sendBody: net.sendBody }));
vi.mock('@/next/core/net/machine', () => ({ gatewayPath: (p: string) => `/agents/api/x${p}` }));

import { keptRead } from '@/next/stores/kept-reads';
import { withProjectName } from '@/next/features/sidebar/profile-layout';
import {
  editProfileSidebar,
  profileSidebarStore,
  refreshProfileSidebar,
  resetProfileSidebar,
} from '@/next/stores/profile-sidebar';
import type { ConvId, ProfileSidebar } from '@/next/protocol/v2';

const doc = (loose: ConvId[]): ProfileSidebar => ({
  projects: [],
  favorites: { groups: [], loose },
  merged: ['m1'],
});

const answer = (value: { enabled: boolean; rev: number; doc: ProfileSidebar | null }) =>
  net.getPage.mockResolvedValueOnce({ ok: true, value });

// The cluster answered «not kept» for a moment it could not list the person's machines; the page then drew
// one machine's own favorites (an older order) and the person's again with the next answer, every half minute.
describe('the person sidebar under a cluster that answers «off» for a moment', () => {
  beforeEach(() => {
    net.getPage.mockReset();
    net.sendBody.mockReset();
    resetProfileSidebar();
  });

  it('keeps the person layout through the cycle on, off, on', async () => {
    const mine = doc(['tab-b', 'tab-a']);
    const seen: string[] = [];
    const stop = profileSidebarStore.subscribe(() => {
      const v = profileSidebarStore.get();
      seen.push(v.k === 'ready' ? v.doc.favorites.loose.join() : v.k);
    });
    answer({ enabled: true, rev: 4, doc: mine });
    await refreshProfileSidebar();
    answer({ enabled: false, rev: 0, doc: null });
    await refreshProfileSidebar();
    answer({ enabled: true, rev: 4, doc: mine });
    await refreshProfileSidebar();
    stop();
    expect(seen.every((s) => s === 'tab-b,tab-a')).toBe(true);
    const v = profileSidebarStore.get();
    expect(v.k === 'ready' && v.rev).toBe(4);
  });

  it('is off when the cluster keeps none from the start of the session', async () => {
    answer({ enabled: false, rev: 0, doc: null });
    await refreshProfileSidebar();
    expect(profileSidebarStore.get().k).toBe('off');
  });

  it('rejects a name taken on a newer revision without replacing that revision', async () => {
    const work = { id: 'pp-work', name: 'Work', createdAt: 1, members: [] };
    const original = { ...doc([]), projects: [work] };
    const latest = { ...original, projects: [work, { ...work, id: 'pp-new', name: 'New' }] };
    answer({ enabled: true, rev: 1, doc: original });
    await refreshProfileSidebar();
    net.sendBody.mockResolvedValueOnce({ ok: true, value: { conflict: true, rev: 2, doc: latest } });
    await expect(
      editProfileSidebar((current) => withProjectName(current, 'pp-work', 'new')),
    ).rejects.toThrow();
    expect(net.sendBody).toHaveBeenCalledTimes(1);
    expect(profileSidebarStore.get()).toEqual({ k: 'ready', rev: 2, doc: latest });
  });

  it('discards a late read even if the previous profile had a much higher revision', async () => {
    let finish!: () => void;
    net.getPage.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = () => resolve({ ok: true, value: { enabled: true, rev: 99, doc: doc(['tab-first']) } });
        }),
    );
    const pending = refreshProfileSidebar();
    resetProfileSidebar();
    const next = { enabled: true, rev: 1, doc: doc(['tab-second']) };
    answer(next);
    await refreshProfileSidebar();
    finish();
    await pending;
    expect(profileSidebarStore.get()).toEqual({ k: 'ready', rev: 1, doc: next.doc });
    expect(keptRead('profile-sidebar')).toEqual(next);
  });

  it.each([false, true])(
    'retires old writes, retries and queued changes on reset (conflict %s)',
    async (conflict) => {
      answer({ enabled: true, rev: 12, doc: doc(['tab-first']) });
      await refreshProfileSidebar();
      let finish!: () => void;
      net.sendBody.mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            finish = () => resolve({ ok: true, value: { conflict, rev: 13, doc: doc(['tab-other']) } });
          }),
      );
      const first = editProfileSidebar(() => doc(['tab-first-change']));
      const waiting = vi.fn(() => doc(['tab-queued']));
      const second = editProfileSidebar(waiting);
      await Promise.resolve();
      expect(net.sendBody).toHaveBeenCalledTimes(1);

      resetProfileSidebar();
      answer({ enabled: true, rev: 1, doc: doc(['tab-second']) });
      await refreshProfileSidebar();
      net.sendBody.mockResolvedValueOnce({ ok: true, value: { conflict: false, rev: 2 } });
      const mine = doc(['tab-second-change']);
      await expect(editProfileSidebar(() => mine)).resolves.toBe(true);
      finish();
      await expect(first).rejects.toThrow();
      await expect(second).rejects.toThrow();
      expect(waiting).not.toHaveBeenCalled();
      expect(net.sendBody).toHaveBeenCalledTimes(2);
      expect(profileSidebarStore.get()).toEqual({ k: 'ready', rev: 2, doc: mine });
      expect(keptRead('profile-sidebar')).toEqual({ enabled: true, rev: 2, doc: mine });
    },
  );

  it('writes nothing by itself: only an edit sends the layout', async () => {
    answer({ enabled: true, rev: 1, doc: doc(['tab-a']) });
    await refreshProfileSidebar();
    answer({ enabled: false, rev: 0, doc: null });
    await refreshProfileSidebar();
    expect(net.sendBody).not.toHaveBeenCalled();
  });
});
