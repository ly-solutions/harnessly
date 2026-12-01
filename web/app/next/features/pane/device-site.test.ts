import { describe, expect, it } from 'vitest';
import { appConfig } from '@/platform/config';
import {
  deviceFrameSrc,
  deviceSiteOf,
  hasNativeLinkCandidate,
  nativeLookupRef,
  usesMachinePreview,
} from '@/next/features/pane/device-site';
import { placeDeviceSite, type IPaneTabs } from '@/next/features/pane/pane-tabs';

describe('device site links', () => {
  it('keeps the unchanged URL off the viewer request, including query and fragment', () => {
    const address = 'https://private.example:8443/report?token=fixture%2Flink#part/2';
    const target = new URL(deviceFrameSrc('/agents', address), 'https://shell.example');
    expect(target.origin + target.pathname).toBe('https://shell.example/agents/__hl/device-frame.html');
    expect(target.search).toBe('');
    expect(decodeURIComponent(target.hash.slice(1))).toBe(address);
  });

  it('does not use the VM for an unconfigured private address or send login parameters for a native candidate', () => {
    const config = { ...appConfig(), connectionHosts: ['wiki.example:8443'] };
    const address = deviceSiteOf('https://unlisted.internal/private')!;
    expect(usesMachinePreview(address, config.standDomain)).toBe(false);
    expect(hasNativeLinkCandidate(address, config, false)).toBe(false);
    const wiki = deviceSiteOf('https://wiki.example:8443/viewpage.action?pageId=123&session=fixture#login')!;
    expect(hasNativeLinkCandidate(wiki, config, false)).toBe(true);
    expect(nativeLookupRef(wiki)).toBe('https://wiki.example:8443/viewpage.action?pageId=123');
  });

  it('rejects credentials and non-web destinations, and keeps existing machine previews separate', () => {
    for (const address of [
      'javascript:alert(1)',
      'file:///tmp/file',
      'https://user:pass@site.test/',
      '//site.test',
    ]) {
      expect(deviceSiteOf(address)).toBeNull();
    }
    expect(usesMachinePreview(deviceSiteOf('http://localhost:5173/')!, null)).toBe(true);
    expect(usesMachinePreview(deviceSiteOf('https://s.preview.example/app')!, '.preview.example')).toBe(true);
    expect(usesMachinePreview(deviceSiteOf('https://not-preview.example/app')!, '.preview.example')).toBe(
      false,
    );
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
