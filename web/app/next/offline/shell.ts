/** The hub's shared workspace shell is independent of notifications and web-push permission. */
export const registerWorkspaceShell = (base: string): void => {
  if (!document.querySelector<HTMLMetaElement>('meta[name="harnessly-workspace-config"]')?.content) return;
  if (!navigator.serviceWorker) return;
  window.addEventListener('harnessly:workspace-inactive', () => void forgetWorkspaceShell(base));
  const protocol = (window as { harnesslyWorkspaceProtocol?: string }).harnesslyWorkspaceProtocol;
  const source = new URL(`${base}sw.js?workspace=1`, location.origin);
  if (protocol) source.searchParams.set('shell', protocol);
  void navigator.serviceWorker.register(source, { scope: base }).catch(() => undefined);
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
