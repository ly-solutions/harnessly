/**
 * A feature stand — `https://<slug><standDomain>`, made by a pipeline an agent started — is the one external
 * address the right panel opens without the person typing it: from a command of the agent or by itself when the
 * conversation names it. The list is this one shape and nothing else, so an address that came in through a tool's
 * output cannot put a page of its choosing in the trusted panel. The panel's own slots (`ai-…`) and the sign-in host
 * (`auth.`) of the stands are not stands. No stand domain configured: nothing is a stand.
 */
import { appConfig } from '@/platform/config';

const LABEL = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/;
const NOT_STANDS = /^(?:ai-|auth$)/;

export const isStandHost = (host: string): boolean => {
  const domain = appConfig().standDomain;
  if (!domain || typeof host !== 'string' || !host.endsWith(domain)) return false;
  const label = host.slice(0, -domain.length);
  return LABEL.test(label) && !NOT_STANDS.test(label);
};

/** The stand's address as the browser tab takes it (`https://host/path`), or null for anything that is not a stand. */
export const standUrlOf = (text: string): string | null => {
  let url: URL;
  try {
    url = new URL(text.trim());
  } catch {
    return null;
  }
  if (url.protocol !== 'https:' || url.username || url.password || url.port || !isStandHost(url.hostname))
    return null;
  const path = `${url.pathname}${url.search}`;
  return `https://${url.hostname}${path === '/' ? '' : path}`;
};
