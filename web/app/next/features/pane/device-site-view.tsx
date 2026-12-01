import { useState } from 'react';
import { appBasePath } from '@/platform/config';
import { t } from '@/next/i18n';
import { Button } from '@/next/ui/button';
import { deviceFrameSrc, deviceSiteOf } from '@/next/features/pane/device-site';
import type { OpenChoice } from '@/next/protocol/v2';

export const DeviceSiteView = ({
  address,
  externalOnly,
  accounts,
  onOpenTask,
}: {
  address: string;
  externalOnly?: boolean;
  accounts?: OpenChoice[];
  onOpenTask: (target: string) => void;
}) => {
  const [attempt, setAttempt] = useState(0);
  const url = deviceSiteOf(address);
  if (!url) return null;
  const choosingAccount = Boolean(accounts?.length);
  const canFrame =
    !choosingAccount && !externalOnly && (window.location.protocol !== 'https:' || url.protocol === 'https:');
  const base = document.querySelector('meta[name="hub-base"]')?.getAttribute('content') ?? appBasePath();

  return (
    <section className="hx-device-site" aria-label={url.host}>
      <div className="hx-device-site__bar">
        <div className="hx-device-site__where">
          <strong title={url.host}>{url.host}</strong>
          <span>
            {t(choosingAccount ? 'next.connections.accounts.route.runtime' : 'next.pane.deviceNetwork')}
          </span>
        </div>
        {canFrame && <Button onClick={() => setAttempt((n) => n + 1)}>{t('next.pane.deviceRetry')}</Button>}
        <a href={address} target="_blank" rel="noopener noreferrer">
          {t('next.pane.linkOriginal')}
        </a>
      </div>
      {accounts?.length ? (
        <div className="hx-device-site__accounts">
          <h3>{t('next.pane.deviceAccountTitle')}</h3>
          <p>{t('next.pane.deviceAccountHint')}</p>
          {accounts
            .filter((choice) => choice.tab === 'task')
            .map((choice) => (
              <Button key={choice.target} onClick={() => onOpenTask(choice.target)}>
                {choice.label}
                {choice.detail ? ` · ${choice.detail}` : ''}
              </Button>
            ))}
        </div>
      ) : (
        <p className="hx-device-site__hint">
          {t(canFrame ? 'next.pane.deviceSignIn' : 'next.pane.linkEmbed')}
        </p>
      )}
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
