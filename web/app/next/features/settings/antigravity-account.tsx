import type { ReactNode } from 'react';
import ProviderCard, { PROVIDER_CARD_STATE } from '@/next/features/limits/provider-card';
import { thirdPartyLimits, type ProviderLimits } from '@/next/features/limits/model';
import { FormError, Group, Note, SetButton } from '@/next/features/settings/rows';
import { t } from '@/next/i18n';
import type { MachineAgent } from '@/next/protocol/v2';

export const agyAccounts = (limits: ProviderLimits | null) => {
  if (!limits) return [];
  const other = thirdPartyLimits(limits);
  const gemini = { key: 'main', name: 'Gemini', plan: limits.plan, limits, spend: null };
  return other
    ? [gemini, { key: '3p', name: t('next.limits.pool'), plan: null, limits: other, spend: null }]
    : [gemini];
};
export const antigravityStatus = (agent: MachineAgent) => t(`next.settings.antigravity.${agent.status}`);

/** Google sign-in belongs to the machine's CLI, not to the app's key or device-code flows. */
export const AntigravityAccount = ({
  agent,
  limits,
  usage,
  installing = false,
  installError = null,
  onInstall,
}: {
  agent?: MachineAgent;
  limits?: ProviderLimits | null;
  /** Its limits spelled out under the card. */
  usage?: ReactNode;
  installing?: boolean;
  installError?: string | null;
  onInstall?: () => void;
}) => {
  const name = t('next.settings.section.antigravity');
  if (!agent && !onInstall) return <Note>{t('next.settings.antigravity.unavailable')}</Note>;
  const missing = !agent || agent.status === 'missing';
  const ready = agent?.status === 'ready';
  const sub = agent
    ? [antigravityStatus(agent), agent.version].filter(Boolean).join(' · ')
    : t('next.settings.antigravity.missing');
  return (
    <>
      <Group title={t('next.settings.agentPage.account')} card="hx-pcards hx-apage__account">
        <ProviderCard
          logo={<i className="hx-agent" data-agent="antigravity" aria-hidden="true" />}
          name={name}
          sub={sub}
          state={ready ? PROVIDER_CARD_STATE.on : PROVIDER_CARD_STATE.off}
          side={
            missing && onInstall ? (
              <SetButton tone="primary" icon="download" busy={installing} onClick={onInstall}>
                {installing ? t('next.settings.installing') : t('next.settings.install')}
              </SetButton>
            ) : undefined
          }
          accounts={agyAccounts(limits ?? null)}
        >
          {ready && usage}
        </ProviderCard>
      </Group>
      {installError && <FormError>{installError}</FormError>}
      {agent?.status === 'login-required' && (
        <Note>
          {t('next.settings.antigravity.login')} <code>agy acp --login</code>
        </Note>
      )}
    </>
  );
};
