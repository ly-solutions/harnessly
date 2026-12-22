import { describe, expect, it, vi } from 'vitest';

// A machine's own page (/m/<id>/) whose documents the hub keeps: the pane is asked for the hub's path.
vi.mock('@/platform/config', async (importOriginal) => {
  const real = await importOriginal<typeof import('@/platform/config')>();
  return {
    ...real,
    appConfig: () => ({
      ...real.appConfig(),
      basePath: '/m/vm-1',
      readerUrl: 'https://hub.example.com/agents/docs/{slug}',
    }),
  };
});

const { docSlugOf, isPaneDocPath } = await import('@/lib/hl-doc-path');

describe("the hub's reader on a machine's own page", () => {
  it('is a document of the pane, next to the own route', () => {
    expect(isPaneDocPath('/agents/docs/plan-x1')).toBe(true);
    expect(isPaneDocPath('/m/vm-1/docs/plan-x1')).toBe(true);
    for (const other of [
      '/docs/plan-x1',
      '/agents/docs/',
      '/agents/docs/a/b',
      '/agents/chats/plan-x1',
      'https://hub.example.com/agents/docs/plan-x1',
    ])
      expect(isPaneDocPath(other)).toBe(false);
  });

  it('tells the document of its address, and of no other host', () => {
    expect(docSlugOf('https://hub.example.com/agents/docs/plan-x1')).toBe('plan-x1');
    expect(docSlugOf('https://hub.example.com/agents/chats/plan-x1')).toBeNull();
    expect(docSlugOf('https://other.example.com/agents/docs/plan-x1')).toBeNull();
  });
});
