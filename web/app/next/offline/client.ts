import { appBasePath } from '@/platform/config';
import { forgetWorkspaceShell } from '@/next/offline/shell';
import { owner, selectOwner, saveCopy, type Copy } from './storage';

/** The base of the app's pages, where the service worker and the offline copies live; read when used, not on import. */
export const offlineBase = (): string => appBasePath().replace(/\/$/, '') + '/';
let confirmed: string | null = null;
export function confirmOfflineOwner(person: string | null) {
  confirmed = person;
  selectOwner(offlineBase(), person);
}
export function copyWriter() {
  const person = owner(offlineBase());
  if (!person || person !== confirmed) return null;
  return (key: string[], title: string, kind: Copy['kind'], body: Blob, revision?: number) =>
    saveCopy(offlineBase(), person, { id: JSON.stringify(key), title, kind, body, revision, at: Date.now() });
}

/** Drops the saved workspace document when the session ends. */
export const forgetOfflinePage = (): void => void forgetWorkspaceShell(offlineBase()).catch(() => undefined);
