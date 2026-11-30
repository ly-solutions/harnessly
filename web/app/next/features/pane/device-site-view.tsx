import { useState } from 'react';
import { appBasePath } from '@/platform/config';
import { t } from '@/next/i18n';
import { Button } from '@/next/ui/button';
import { deviceFrameSrc, deviceSiteOf } from '@/next/features/pane/device-site';

export const DeviceSiteView = ({ address, externalOnly }: { address: string; externalOnly?: boolean }) => {
  const [attempt, setAttempt] = useState(0);
  const url = deviceSiteOf(address);
  if (!url) return null;
  const canFrame = !externalOnly && (window.location.protocol !== 'https:' || url.protocol === 'https:');
  const base = document.querySelector('meta[name="hub-base"]')?.getAttribute('content') ?? appBasePath();

  return (
    <section className="hx-device-site" aria-label={url.host}>
      <div className="hx-device-site__bar">
        <div className="hx-device-site__where">
          <strong title={url.host}>{url.host}</strong>
          <span>{t('next.pane.deviceNetwork')}</span>
        </div>
        {canFrame && <Button onClick={() => setAttempt((n) => n + 1)}>{t('next.pane.deviceRetry')}</Button>}
        <a href={address} target="_blank" rel="noopener noreferrer">
          {t('next.pane.linkOriginal')}
        </a>
      </div>
      <p className="hx-device-site__hint">{t(canFrame ? 'next.pane.deviceSignIn' : 'next.pane.linkEmbed')}</p>
      {canFrame && (
        <iframe
          className="hx-device-site__frame"
          key={attempt}
          title={url.host}
          sandbox="allow-forms allow-scripts"
          referrerPolicy="no-referrer"
          src={deviceFrameSrc(base, address)}
        />
      )}
    </section>
  );
};
