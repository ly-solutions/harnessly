import ProviderCard, { PROVIDER_CARD_STATE } from '@/next/features/limits/provider-card';
import type { ProviderLimits } from '@/next/features/limits/model';
import { Group, Note } from '@/next/features/settings/rows';
import { t } from '@/next/i18n';
import type { MachineAgent } from '@/next/protocol/v2';

export const antigravityStatus = (agent: MachineAgent) => t(`next.settings.antigravity.${agent.status}`);

/** Google sign-in belongs to the machine's CLI, not to the app's key or device-code flows. */
export const AntigravityAccount = ({
  agent,
  limits,
}: {
  agent?: MachineAgent;
  limits?: ProviderLimits | null;
}) => {
  if (!agent) return <Note>{t('next.settings.antigravity.unavailable')}</Note>;
  const name = t('next.settings.section.antigravity');
  const ready = agent.status === 'ready';
  return (
    <>
      <Group title={t('next.settings.agentPage.account')} card="hx-pcards hx-apage__account">
        <ProviderCard
          logo={<i className="hx-agent" data-agent="antigravity" aria-hidden="true" />}
          name={name}
          sub={[antigravityStatus(agent), agent.version].filter(Boolean).join(' · ')}
          state={ready ? PROVIDER_CARD_STATE.on : PROVIDER_CARD_STATE.off}
          accounts={ready && limits ? [{ key: 'main', name, plan: limits.plan, limits, spend: null }] : []}
        />
      </Group>
      {agent.status === 'login-required' && (
        <Note>
          {t('next.settings.antigravity.login')} <code>agy acp --login</code>
        </Note>
      )}
      {ready && !limits && <Note>{t('next.settings.antigravity.quotaUnavailable')}</Note>}
    </>
  );
};
