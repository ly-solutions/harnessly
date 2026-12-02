import { describe, expect, it } from 'vitest';
import { deviceSiteOf } from '@/next/features/pane/device-site';
import { placeDeviceSite, type IPaneTabs } from '@/next/features/pane/pane-tabs';

describe('device site links', () => {
  it('rejects credentials and non-web destinations', () => {
    for (const address of [
      'javascript:alert(1)',
      'file:///tmp/file',
      'https://user:pass@site.test/',
      '//site.test',
    ]) {
      expect(deviceSiteOf(address)).toBeNull();
    }
    expect(deviceSiteOf('https://tracker.example/issue/ABC-1')?.host).toBe('tracker.example');
  });

  it('reuses the original link tab, never the VM browser', () => {
    const state: IPaneTabs = { tabs: [{ kind: 'agent-browser', id: 'vm' }], active: 'vm', unread: [] };
    const address = 'https://private.example/view#section';
    const first = placeDeviceSite(state, address, false, () => 'device');
    const again = placeDeviceSite(first, address, true, () => 'another');
    expect(again.active).toBe('device');
    expect(again.tabs).toEqual([
      { kind: 'agent-browser', id: 'vm' },
      { kind: 'device-site', id: 'device', address, externalOnly: true },
    ]);
  });
});
