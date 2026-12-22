// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { usesHttp1 } from '@/next/core/net/http';

interface IEntry {
  name: string;
  nextHopProtocol: string;
}

const page = (address: string, navigation: string | null, resources: IEntry[] = []) => {
  vi.stubGlobal('location', new URL(address));
  vi.spyOn(performance, 'getEntriesByType').mockImplementation((type) => {
    if (type === 'resource') return resources as unknown as PerformanceEntryList;
    return (navigation === null
      ? []
      : [{ name: address, nextHopProtocol: navigation }]) as unknown as PerformanceEntryList;
  });
};

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('usesHttp1', () => {
  it("takes the page's own protocol when the network answered it", () => {
    page('https://app.example.com/', 'http/1.1');
    expect(usesHttp1()).toBe(true);
    page('https://app.example.com/', 'h2');
    expect(usesHttp1()).toBe(false);
  });

  it('a page the service worker answered over plain http is HTTP/1.1', () => {
    page('http://127.0.0.1:8080/', '');
    expect(usesHttp1()).toBe(true);
  });

  it("over TLS the page's own requests past the worker tell", () => {
    const other = { name: 'https://cdn.example.com/a.js', nextHopProtocol: 'http/1.1' };
    const kept = { name: 'https://app.example.com/assets/a.js', nextHopProtocol: '' };
    const api = (nextHopProtocol: string) => ({ name: 'https://app.example.com/api/v2/me', nextHopProtocol });
    page('https://app.example.com/', '', [other, kept, api('http/1.1')]);
    expect(usesHttp1()).toBe(true);
    page('https://app.example.com/', '', [other, kept, api('h2')]);
    expect(usesHttp1()).toBe(false);
    page('https://app.example.com/', '', [other, kept]);
    expect(usesHttp1()).toBe(false);
  });

  it('knows nothing without a navigation entry', () => {
    page('http://127.0.0.1:8080/', null);
    expect(usesHttp1()).toBe(false);
  });
});
