// The limits of the person's accounts in Settings, wired to the machines: one account of the open machine with its
// «Обновить», and the same provider's accounts on the person's other machines, each named by its machine.
import type { ReactNode } from 'react';
import { LimitsAsked, useFleetLimits, useLimitsRefresh, type TKnownLimits } from '@/next/bindings/use-limits';
import { isOwnOnlineMachine } from '@/next/features/composer/fleet-agents';
import { API_PROFILE, limitsOfOwner, type ProviderLimits } from '@/next/features/limits/model';
import { AccountUsage } from '@/next/features/settings/account-usage';
import { Group } from '@/next/features/settings/rows';
import { t } from '@/next/i18n';
import type { MachineAgent, MachineId, ProfileVendor, Provider } from '@/next/protocol/v2';
import { useMachines, type MachineView } from '@/next/stores/machines';
import '@/next/styles/agent-page.css';

interface IAccountLimitsProps {
  machine: MachineId;
  /** The account's key on the machine: `claude`, `cx-…`, `api:glm/…`. */
  account: string;
  limits: ProviderLimits | null;
  /** The machine has not said anything yet. */
  loading?: boolean;
  pool?: string;
  children?: ReactNode;
}

/** One account's limits with «Обновить», which asks its provider through the machine. */
export const AccountLimits = ({ machine, account, ...usage }: IAccountLimitsProps) => (
  <AccountUsage {...usage} refresh={useLimitsRefresh(machine, account)} />
);

/** Antigravity bills Claude and GPT against a pool of their own: its windows go by the pool's name. */
export const antigravityUsage = (limits: ProviderLimits | null): ProviderLimits | null =>
  limits && {
    ...limits,
    extra: (limits.extra ?? []).map((e) =>
      e.id.startsWith('3p-') || /claude|anthropic/i.test(e.title)
        ? { ...e, title: t('next.limits.pool') }
        : e,
    ),
  };
export const ANTIGRAVITY_POOL = 'Gemini';

/** Which accounts a list is of: an agent's own (and its other sign-ins), or a provider by API of one preset. */
export type TAccountsOf = { provider: Provider } | { preset: string };

interface IFleetAccount {
  key: string;
  name: string;
  limits: ProviderLimits | null;
}

const CODEX_LOGIN = 'cx-';
const API_ACCOUNT = 'x-';
/** Vendors whose subscription or key runs in Claude Code: their cards are on its page. */
const CLAUDE_VENDORS: readonly ProfileVendor[] = ['kimi', 'glm', 'grok'];

const labelOf = (agents: readonly MachineAgent[], profile: string): string | null =>
  agents.flatMap((a) => a.profiles ?? []).find((p) => p.id === profile)?.label ?? null;

/** The accounts of a machine that are connected there, as its own record names them. */
export const accountsOn = (view: MachineView, known: TKnownLimits, of: TAccountsOf): IFleetAccount[] => {
  const { agents } = view.machine;
  if ('preset' in of) {
    return Object.entries(known?.profiles ?? {}).flatMap(([key, limits]) =>
      limits.profile === API_PROFILE + of.preset
        ? [{ key, name: labelOf(agents, API_ACCOUNT + limits.account) ?? '', limits }]
        : [],
    );
  }
  const { provider } = of;
  const agent = agents.find((a) => a.provider === provider);
  if (!agent) return [];
  const own = agent.status === 'ready' ? (known?.[provider] ?? null) : null;
  const out: IFleetAccount[] =
    agent.status === 'ready'
      ? [{ key: provider, name: '', limits: provider === 'antigravity' ? antigravityUsage(own) : own }]
      : [];
  for (const p of agent.profiles ?? []) {
    const limits = known ? limitsOfOwner(known, { provider, profile: p.id }) : null;
    // A vendor's profile may run on a provider by API, whose account is on that provider's page: here only one that has
    // limits of its own.
    const vendors = CLAUDE_VENDORS.includes(p.vendor) && !p.id.startsWith(API_ACCOUNT) && limits !== null;
    if (p.configured && (p.id.startsWith(CODEX_LOGIN) || vendors))
      out.push({ key: p.id, name: p.label, limits });
  }
  return out;
};

/** «На других машинах»: the same provider's accounts on the person's other machines; nothing where there are none. */
export const OtherMachinesLimits = ({ machine, of }: { machine: MachineId; of: TAccountsOf }) => {
  const others = (useMachines() ?? []).filter((v) => v.machine.id !== machine && v.machine.mine !== false);
  const known = useFleetLimits(others.map((v) => v.machine.id));
  const rows = others.flatMap((view) => {
    const { id, name } = view.machine;
    const live = isOwnOnlineMachine(view);
    return accountsOn(view, known.get(id), of).map((account) => ({
      ...account,
      machine: id,
      live,
      title: account.name ? `${name} · ${account.name}` : name,
      loading: live && known.get(id) === undefined,
    }));
  });
  return (
    <>
      {others.filter(isOwnOnlineMachine).map((v) => (
        <LimitsAsked key={v.machine.id} machine={v.machine.id} />
      ))}
      {rows.length > 0 && (
        <Group title={t('next.limits.otherMachines')}>
          {rows.map((row) => (
            <section key={`${row.machine}\n${row.key}`} className="hx-usage__acc" aria-label={row.title}>
              <div className="hx-usage__name">
                <b>{row.title}</b>
                {!row.live && <span>{t('next.limits.machineOff')}</span>}
              </div>
              {row.live ? (
                <AccountLimits
                  machine={row.machine}
                  account={row.key}
                  limits={row.limits}
                  loading={row.loading}
                  pool={row.key === 'antigravity' ? ANTIGRAVITY_POOL : undefined}
                />
              ) : (
                <AccountUsage
                  limits={row.limits}
                  pool={row.key === 'antigravity' ? ANTIGRAVITY_POOL : undefined}
                />
              )}
            </section>
          ))}
        </Group>
      )}
    </>
  );
};
