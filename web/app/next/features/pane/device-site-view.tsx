import { t } from '@/next/i18n';
import { Button } from '@/next/ui/button';
import { deviceSiteOf } from '@/next/features/pane/device-site';
import type { OpenChoice } from '@/next/protocol/v2';

export const DeviceSiteView = ({
  address,
  accounts,
  onOpenTask,
}: {
  address: string;
  externalOnly?: boolean;
  accounts?: OpenChoice[];
  onOpenTask: (target: string) => void;
}) => {
  const url = deviceSiteOf(address);
  if (!url) return null;
  const choosingAccount = Boolean(accounts?.length);

  return (
    <section className="hx-device-site" aria-label={url.host}>
      <div className="hx-device-site__bar">
        <div className="hx-device-site__where">
          <strong title={url.host}>{url.host}</strong>
          <span>
            {t(choosingAccount ? 'next.connections.accounts.route.runtime' : 'next.pane.deviceNetwork')}
          </span>
        </div>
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
        <p className="hx-device-site__hint">{t('next.pane.linkEmbed')}</p>
      )}
    </section>
  );
};
