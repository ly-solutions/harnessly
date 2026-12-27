// Redesigned «Дополнительно» page (Sinopia board #139):
// Beta, Code review (plugins), Extensions, Updates, Developer mode (desktop only),
// Chrome sandbox, Help (5 links), and Account (name, email, Sign out).
import { useEffect, useState, type ReactNode } from 'react';
import { Group, LinkRow } from '@/next/features/settings/rows';
import { t } from '@/next/i18n';
import { goTo, ROUTE } from '@/next/routes/routes';

const ASK_MS = 3000;

export interface IMorePageProps {
  beta: ReactNode;
  plugins: ReactNode;
  extensions: ReactNode;
  updates: ReactNode;
  developer: ReactNode;
  chromeSandbox: ReactNode;
  account: {
    name: string;
    hint: string | null;
    canSignOut: boolean;
  };
  onSignOut: () => void;
}

const HELP_LINKS = [
  { label: 'next.settings.more.learn', route: { kind: ROUTE.learn } as const },
  { label: 'next.settings.more.docs', route: { kind: ROUTE.help, section: null, page: null } as const },
  { label: 'next.settings.more.keys', route: { kind: ROUTE.settings, section: 'keys' } as const },
  { label: 'next.settings.more.background', route: { kind: ROUTE.settings, section: 'smart' } as const },
  {
    label: 'next.settings.more.connections',
    route: { kind: ROUTE.settings, section: 'connections' } as const,
  },
] as const;

const SignOutRow = ({ account, onSignOut }: Pick<IMorePageProps, 'account' | 'onSignOut'>) => {
  const [asking, setAsking] = useState(false);
  useEffect(() => {
    if (!asking) return;
    const timer = setTimeout(() => setAsking(false), ASK_MS);
    return () => clearTimeout(timer);
  }, [asking]);

  if (!account.canSignOut) {
    return (
      <div className="hx-set__row" data-type="link">
        <div className="hx-set__row-text">
          <span className="hx-set__row-label">{account.name}</span>
          {account.hint && <span className="hx-set__row-hint">{account.hint}</span>}
        </div>
      </div>
    );
  }
  return (
    <LinkRow
      label={account.name}
      hint={account.hint}
      action={asking ? t('next.settings.general.signOutSure') : t('next.settings.general.signOut')}
      onAction={() => (asking ? onSignOut() : setAsking(true))}
    />
  );
};

const MorePage = ({
  beta,
  plugins,
  extensions,
  updates,
  developer,
  chromeSandbox,
  account,
  onSignOut,
}: IMorePageProps) => (
  <>
    {beta}
    {plugins}
    {extensions}
    {updates}
    {developer}
    {chromeSandbox}

    <Group title={t('next.settings.more.help')}>
      {HELP_LINKS.map((item) => (
        <LinkRow
          key={item.label}
          label={t(item.label)}
          action={t('next.settings.more.open')}
          onAction={() => goTo(item.route)}
        />
      ))}
    </Group>

    <Group title={t('next.settings.more.account')}>
      <SignOutRow account={account} onSignOut={onSignOut} />
    </Group>
  </>
);

export default MorePage;
