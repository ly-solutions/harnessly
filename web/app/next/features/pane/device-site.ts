import { siteCovers, siteOf } from '@/next/features/chat/pane-sites';
import type { IAppConfig } from '@/platform/config';

/** The original string is kept for navigation; the parsed URL is only for validation and display. */
export const deviceSiteOf = (address: string | null): URL | null => {
  if (!address || !/^https?:\/\//i.test(address) || /[\p{Cc}\s]/u.test(address)) return null;
  try {
    const url = new URL(address);
    return url.hostname && !url.username && !url.password ? url : null;
  } catch {
    return null;
  }
};

export const usesMachinePreview = (url: URL, standDomain: string | null): boolean => {
  if (/^(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\])$/i.test(url.hostname)) return true;
  const domain = standDomain?.replace(/^\.+/, '').toLowerCase();
  return Boolean(domain && url.hostname.toLowerCase().endsWith(`.${domain}`));
};

/** Only ask the runtime about likely native content: a new private site never goes through the machine to open. */
export const hasNativeLinkCandidate = (url: URL, config: IAppConfig, review: boolean): boolean => {
  if (review) return true;
  const matches = (host: string) => {
    const site = siteOf(host);
    return site !== null && siteCovers(site, url);
  };
  if ([...config.connectionHosts, ...config.trackerHosts, ...config.gitlabHosts].some(matches)) return true;
  return [config.artifactsUrl, config.boardsUrl, config.readerUrl].some((base) => {
    const service = base ? deviceSiteOf(base.replace('{slug}', '')) : null;
    return service?.origin === url.origin;
  });
};

/** Native lookups need the resource path and a few providers' resource identifiers, not login or sharing parameters. */
export const nativeLookupRef = (url: URL): string => {
  const selectors = new URLSearchParams();
  for (const name of ['pageId', 'title', 'issue', 'selectedIssue']) {
    const value = url.searchParams.get(name);
    if (value) selectors.set(name, value);
  }
  const query = selectors.toString();
  return `${url.origin}${url.pathname}${query ? `?${query}` : ''}`;
};

/** The address, including its own fragment, is not sent to the server that serves the viewer. */
export const deviceFrameSrc = (base: string, address: string): string =>
  `${base}/__hl/device-frame.html#${encodeURIComponent(address)}`;
