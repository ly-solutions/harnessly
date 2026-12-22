// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { notePrefWrite } from '@/next/core/pref-write';
import { planSync } from '@/next/stores/synced-prefs';

const shell = vi.hoisted(() => ({
  kept: null as Record<string, string | null> | null,
  calls: [] as { op: string; args: Record<string, unknown> }[],
  onState: null as ((raw: unknown) => void) | null,
}));

vi.mock('@/platform/config', async (importOriginal) => {
  const real = await importOriginal<typeof import('@/platform/config')>();
  return { ...real, appConfig: () => ({ ...real.appConfig(), desktop: { role: null, sidebar: 'shared' } }) };
});

vi.mock('@/next/lib/native/native', () => ({
  nativeShell: async () => ({
    has: () => true,
    call: async (_method: string, p: { op: string; args: Record<string, unknown> }) => {
      shell.calls.push(p);
      if (p.op === 'appearance') return { appearance: shell.kept };
      if (p.op === 'appearance.set') shell.kept = { ...shell.kept, ...(p.args.values as object) };
      return undefined;
    },
    on: (_event: string, cb: (raw: unknown) => void) => {
      shell.onState = cb;
      return () => {};
    },
  }),
}));

describe('startDesktopAppearance', () => {
  beforeEach(() => localStorage.clear());

  it('keeps the look in the app: out of the settings, moved in once, followed and written back', async () => {
    localStorage.setItem('hl-theme', 'dark');
    localStorage.setItem('hl:beta', '{"x":true}');
    const { startDesktopAppearance } = await import('@/next/stores/desktop-appearance');
    startDesktopAppearance();

    // The settings neither take the look in nor paint theirs over it; other choices still go there.
    const plan = planSync(
      { synced: true, values: { 'hl-theme': 'light', 'hl-palette': 'rose' } },
      { 'hl-theme': 'dark', 'hl:beta': '{"x":true}' },
    );
    expect(plan).toEqual({ k: 'apply', writes: { 'hl:beta': null } });

    // The app kept nothing: this page's look moves in.
    await vi.waitFor(() =>
      expect(shell.kept).toEqual({ 'hl-theme': 'dark', 'hl-palette': null, 'hx-looks': null }),
    );

    // Another server's page changed the palette: this one follows.
    shell.onState?.({ appearance: { 'hl-theme': 'dark', 'hl-palette': 'forest', 'hx-looks': null } });
    expect(localStorage.getItem('hl-palette')).toBe('forest');

    // A write here goes to the app, not to the settings.
    localStorage.setItem('hl-theme', 'light');
    notePrefWrite('hl-theme');
    await vi.waitFor(() => expect(shell.kept?.['hl-theme']).toBe('light'));

    // The echo of the old state does not undo a newer local write.
    shell.onState?.({ appearance: { 'hl-theme': 'light', 'hl-palette': 'forest', 'hx-looks': null } });
    expect(localStorage.getItem('hl-theme')).toBe('light');
  });
});
