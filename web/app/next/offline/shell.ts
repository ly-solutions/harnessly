const isWorkspaceShell = () =>
  Boolean(document.querySelector<HTMLMetaElement>('meta[name="harnessly-workspace-config"]')?.content);

/** Push and the workspace shell use the same registration for this scope. */
export const appWorkerScript = (base: string): string => {
  const source = `${base}sw.js`;
  if (!isWorkspaceShell()) return source;
  const protocol = (window as { harnesslyWorkspaceProtocol?: string }).harnesslyWorkspaceProtocol;
  const navigation = performance.getEntriesByType('navigation')[0]?.name ?? location.href;
  const benchmark = new URL(navigation).searchParams.get('bench-shell');
  const extra = benchmark === 'http' || benchmark === 'preload' ? `&bench-shell=${benchmark}` : '';
  return `${source}?workspace=1${protocol ? `&shell=${encodeURIComponent(protocol)}` : ''}${extra}`;
};

/** The hub's shared workspace shell is independent of notifications and web-push permission. */
export const registerWorkspaceShell = (base: string): void => {
  if (!isWorkspaceShell() || !navigator.serviceWorker) return;
  window.addEventListener('harnessly:workspace-inactive', () => void forgetWorkspaceShell(base));
  void navigator.serviceWorker.register(appWorkerScript(base), { scope: base }).catch(() => undefined);
};

/** A successful sign-out or a desktop space switch drops the HTML while keeping immutable build files. */
export const forgetWorkspaceShell = async (base: string): Promise<void> => {
  const registration = await navigator.serviceWorker?.getRegistration(base).catch(() => undefined);
  const workers =
    registration?.scope === new URL(base, location.origin).href
      ? [registration.active, registration.waiting, registration.installing]
      : [];
  await Promise.all(
    workers
      .filter((worker) => !!worker)
      .map(
        (worker) =>
          new Promise<void>((resolve) => {
            const channel = new MessageChannel();
            const finish = () => {
              clearTimeout(deadline);
              channel.port1.close();
              resolve();
            };
            const deadline = setTimeout(finish, 1000);
            channel.port1.onmessage = finish;
            try {
              worker.postMessage({ type: 'hx-forget-page' }, [channel.port2]);
            } catch {
              finish();
            }
          }),
      ),
  );
  // The legacy worker did not acknowledge the message, and a service worker may be unavailable.
  if (!globalThis.caches) return;
  const prefix = 'hx-app:' + encodeURIComponent(base) + ':';
  const key = new URL(`${base}_workspace-shell`, location.origin).href;
  await Promise.all([
    caches.delete(`${prefix}page`),
    ...(await caches.keys())
      .filter((name) => name.startsWith(prefix) && name !== `${prefix}page`)
      .map(async (name) => (await caches.open(name)).delete(key)),
  ]).catch(() => undefined);
};
