import { describe, expect, it } from 'vitest';
import { isHubCall, parseHubCard } from '@/next/features/app-views/card';
import { cardDocument, HUB_CARD_CSP } from '@/next/features/app-views/hub-card';

const ID = '0123456789abcdef0123456789abcdef';
const out = JSON.stringify({
  _meta: { ui: { resourceUri: `ui://hub/${ID}` } },
  connection: 'weather',
  tool: 'forecast',
  content: [{ type: 'text', text: '12°' }],
  structuredContent: { temp: 12 },
});

describe('a connected server card through the hub (HRN-1969)', () => {
  it('is read off the hub call step only', () => {
    expect(isHubCall('mcp__harnessly-hub__call')).toBe(true);
    expect(isHubCall('mcp__plugin_x_y__call')).toBe(false);
    expect(parseHubCard('mcp__harnessly-hub__call', out)).toMatchObject({
      id: ID,
      connection: 'weather',
      tool: 'forecast',
      structuredContent: { temp: 12 },
    });
    expect(parseHubCard('mcp__other__call', out)).toBeNull();
    expect(parseHubCard('mcp__harnessly-hub__call', out.replace(ID, '../x'))).toBeNull();
    expect(parseHubCard('mcp__harnessly-hub__call', '12°')).toBeNull();
  });

  it('puts the CSP first and the host variables on :root, past any doctype of the page', () => {
    const doc = cardDocument('<!DOCTYPE html><p>x</p>', { '--color-text-primary': 'red</style>' }, 'dark');
    expect(
      doc.startsWith(`<!doctype html><meta http-equiv="Content-Security-Policy" content="${HUB_CARD_CSP}">`),
    ).toBe(true);
    expect(doc).toContain('--color-text-primary:red/style');
    expect(doc).toContain('color-scheme:dark');
    expect(doc).not.toContain('<!DOCTYPE');
    expect(HUB_CARD_CSP).toContain("connect-src 'none'");
  });
});
