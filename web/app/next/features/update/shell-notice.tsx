// «Обновите приложение для компьютера»: the pill of «Вышла новая версия» (.hx-net) for a desktop shell older than the
// manifest's minShell. The page comes from the server, so this is the only thing a shell's update is ever
// needed for; put away, it stays away until the page reloads.
import { useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import Icon from '@/next/ui/icon';
import { usePortalContainer } from '@/next/ui/portal';
import { usePresence } from '@/next/ui/presence';
import { t } from '@/next/i18n';
import { nativeShell } from '@/next/lib/native/native';
import '@/next/styles/connection.css';

/** Harnessly for Mac (native/cef): the app that pairs the Mac itself and lets agents use its screen, apps and files. */
export const MAC_APP_URL = 'https://github.com/ly-solutions/harnessly/releases/tag/desktop-cef-nightly';
/** The newest desktop app's installers (.github/workflows/native.yml keeps this release current). */
export const SHELL_DOWNLOAD_URL = 'https://github.com/ly-solutions/harnessly/releases/tag/desktop-latest';
const EXIT_MS = 260;

const ShellNotice = () => {
  const container = usePortalContainer();
  const [outdated, setOutdated] = useState<string | null>(null);
  useEffect(() => {
    let live = true;
    void nativeShell().then((native) => {
      if (live && native?.outdated) setOutdated(native.shell.version);
    });
    return () => {
      live = false;
    };
  }, []);
  const { value, state } = usePresence(outdated, EXIT_MS);
  const host = container?.current;
  if (!value || !host) return null;

  return createPortal(
    <div
      className="hx-net"
      role="status"
      aria-live="polite"
      data-kind="release"
      data-state={state === 'closing' ? 'closing' : 'release'}
    >
      <Icon name="sparkles" size="sm" className="hx-net__icon" />
      <span className="hx-net__text">{t('next.release.shell', { version: value })}</span>
      <a className="hx-net__link" href={SHELL_DOWNLOAD_URL} target="_blank" rel="noopener noreferrer">
        {t('next.release.shellGet')}
      </a>
      <button
        type="button"
        className="hx-net__x"
        aria-label={t('next.release.hide')}
        onClick={() => setOutdated(null)}
      >
        <Icon name="x" size="sm" />
      </button>
    </div>,
    host,
  );
};

export default ShellNotice;
