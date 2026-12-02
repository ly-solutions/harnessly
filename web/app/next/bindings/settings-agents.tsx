// The Settings pages that are about the agent CLIs on the machine: one CLI's own page, «Models and keys», and
// «Skills and MCP». They read the CLIs' files through the runtime and write one change at a time; a row shows the old
// value until the machine has taken the new one.
import { useMachineLimits } from '@/next/bindings/use-limits';
import { useEffect, useState } from 'react';
import { useAccountSpend } from '@/next/bindings/use-account-spend';
import { loadCodexLogins } from '@/next/features/settings/codex-logins-api';
import { isRefused } from '@/next/features/settings/platform-answer';
import {
  useAgentSettings,
  useCatalog,
  useHubEnv,
  type IAgentSettingsHandle,
  type Loaded,
} from '@/next/bindings/settings-data';
import {
  addOwnHubEnv,
  refusalOf,
  removeOwnHubEnv,
  switchHubEnv,
  type IOwnItem,
} from '@/next/features/hub-env/api';
import HubEnvSection from '@/next/features/settings/hub-env-section';
import { CodexLogins } from '@/next/bindings/settings-codex-logins';
import { useAgentCredentials } from '@/next/bindings/settings-credentials';
import { useProviders } from '@/next/bindings/settings-providers';
import { useSpeechKeys } from '@/next/bindings/settings-speech';
import type { SpeechCards } from '@/next/features/providers/speech-cards';
import AccountsSection, {
  AgentConnection,
  VendorKeys,
  gptOf,
  type AccountCard,
  type ICodexLoginCard,
  type VendorCards,
} from '@/next/features/settings/accounts-section';
import AgentSection from '@/next/features/settings/agent-section';
import { AgentAccount, AgentFileNote } from '@/next/features/settings/agent-account';
import { AntigravityAccount } from '@/next/features/settings/antigravity-account';
import { OWN_ACCOUNT, spendKey } from '@/next/features/limits/card-model';
import { EnvGroup, RulesGroup } from '@/next/features/settings/rules-groups';
import {
  EMPTY_RULES,
  skillOn,
  skillRule,
  withRule,
  withoutRule,
  type RuleKind,
} from '@/next/features/settings/rules';
import { Note } from '@/next/features/settings/rows';
import SkillsSection, {
  type ExtFilter,
  type ExtList,
  type ExtTab,
  type IExtension,
} from '@/next/features/settings/skills-section';
import { t } from '@/next/i18n';
import type {
  AgentModel,
  AgentOptionKey,
  AgentOptionValue,
  AgentSettings,
  MachineAgent,
  MachineId,
  Provider as WireProvider,
} from '@/next/protocol/v2';
import { Button } from '@/next/ui/button';
import { adoptClaudeProxy } from '@/next/features/settings/ext-providers-api';
import usePendingList from '@/next/ui/use-pending-list';
import { Skeleton } from '@/next/ui/skeleton';
import Swap from '@/next/ui/swap';

type Provider = WireProvider;

export type Pending = ReturnType<typeof usePendingList>;
export const PROVIDER_LIST = ['claude', 'codex', 'antigravity'] as const satisfies readonly Provider[];

/** The settings of every agent CLI; each is read only while a page that needs it is open. */
export const useAgentPages = (machine: string, needs: Readonly<Record<Provider, boolean>>) => ({
  claude: useAgentSettings(machine, 'claude', needs.claude),
  codex: useAgentSettings(machine, 'codex', needs.codex),
  antigravity: useAgentSettings(machine, 'antigravity', needs.antigravity),
});
export type AgentPages = ReturnType<typeof useAgentPages>;

const Failed = ({ text, onRetry }: { text: string; onRetry: () => void }) => (
  <Note>
    <p>{text}</p>
    <Button size="sm" icon="rotate-ccw" onClick={onRetry}>
      {t('next.settings.retry')}
    </Button>
  </Note>
);

const busyOf = (pending: Pending['pending'], prefix: string): ReadonlySet<string> =>
  new Set(
    [...pending.keys()]
      .filter((key) => key.startsWith(`${prefix}/`))
      .map((key) => key.slice(prefix.length + 1)),
  );

interface IAgentPageProps {
  machine: MachineId;
  /** The machine's name, said at the foot of the page beside the file. */
  machineName: string;
  provider: Provider;
  handle: IAgentSettingsHandle;
  models: readonly AgentModel[];
  pending: Pending;
  antigravity?: MachineAgent;
}

export const AgentPage = (props: IAgentPageProps) => {
  const { state } = props.handle;
  const isAntigravity = props.provider === 'antigravity';
  const limits = useMachineLimits(isAntigravity ? props.machine : null);
  return (
    <>
      {isAntigravity && <AntigravityAccount agent={props.antigravity} limits={limits?.antigravity} />}
      {(!isAntigravity || props.antigravity?.status === 'ready') &&
        (state.k === 'failed' ? (
          <Failed text={state.text} onRetry={props.handle.retry} />
        ) : (
          <Swap ready={state.k === 'ready'} skeleton={<Skeleton className="hx-set__sk" />}>
            {state.k === 'ready' && <AgentLoaded {...props} settings={state.value} />}
          </Swap>
        ))}
    </>
  );
};

const vendorsOf = ({
  state,
  onSave,
  onRemove,
  onTest,
  onSwitch,
  retry,
}: ReturnType<typeof useProviders>): VendorCards => {
  if (state.k === 'ready') return { k: 'ready', presets: state.presets, onSave, onRemove, onTest, onSwitch };
  if (state.k === 'failed') return { k: 'failed', text: state.text, onRetry: retry };
  return { k: 'loading' };
};

const AgentLoaded = ({
  machine,
  machineName,
  provider,
  handle,
  models,
  pending,
  settings,
}: IAgentPageProps & { settings: AgentSettings }) => {
  const { run, pending: waiting } = pending;
  // «Подключение»: the agent is signed in on its own page. The vendors' profiles are read for what the page shows of
  // them: the GPT switch on Codex's, the other vendors' keys on Claude Code's.
  const credentials = useAgentCredentials(machine, provider, settings, handle.retry);
  const vendors = vendorsOf(useProviders(machine));
  const limits = useMachineLimits(machine);
  const spend = useAccountSpend(machine);
  const key = (name: string) => `${provider}/${name}`;
  const onOption = (option: AgentOptionKey, value: AgentOptionValue) =>
    void run(key(option), t('next.settings.failed'), () =>
      handle.patch({ options: [{ key: option, value }] }),
    );
  const rulesBusy = waiting.has(key('rules'));
  const envBusy = waiting.has(key('env'));

  const extra =
    provider === 'claude' && settings.rules ? (
      <>
        <RulesGroup
          rules={settings.rules}
          servers={settings.mcp.map((server) => server.name)}
          busy={rulesBusy}
          onAdd={(kind: RuleKind, rule) =>
            rulesBusy
              ? Promise.resolve(false)
              : run(key('rules'), t('next.settings.failed'), () =>
                  handle.patch((base) => ({ rules: withRule(base.rules ?? EMPTY_RULES, kind, rule) })),
                )
          }
          onRemove={(kind: RuleKind, rule) =>
            rulesBusy
              ? Promise.resolve(false)
              : run(key('rules'), t('next.settings.failed'), () =>
                  handle.patch((base) => ({ rules: withoutRule(base.rules ?? EMPTY_RULES, kind, rule) })),
                )
          }
        />
        <EnvGroup
          env={settings.env}
          busy={envBusy}
          onAdd={(name, value) =>
            run(key('env'), t('next.settings.failed'), () => handle.patch({ envSet: [{ key: name, value }] }))
          }
          onRemove={(name) =>
            run(key('env'), t('next.settings.failed'), () => handle.patch({ envUnset: [name] }))
          }
        />
      </>
    ) : undefined;

  return (
    <>
      {provider !== 'antigravity' && (
        <AgentAccount
          settings={settings}
          credentials={credentials}
          limits={limits?.[provider] ?? null}
          spend={spend?.get(spendKey(provider, OWN_ACCOUNT)) ?? null}
        />
      )}
      {provider !== 'antigravity' && (
        <AgentConnection
          settings={settings}
          busy={waiting.has(key('baseUrl'))}
          gpt={provider === 'codex' && vendors.k === 'ready' ? gptOf(vendors) : null}
          onBaseUrl={(_, url) =>
            run(key('baseUrl'), t('next.settings.failed'), () =>
              handle.patch({ options: [{ key: 'baseUrl', value: url }] }),
            )
          }
          onAdopt={async () => {
            const res = await adoptClaudeProxy(machine);
            if (!('ok' in res)) return t('next.settings.failed');
            handle.retry();
            return null;
          }}
        />
      )}
      {provider === 'codex' && <CodexLogins machine={machine} />}
      <AgentSection
        settings={settings}
        models={models}
        busy={busyOf(waiting, provider)}
        onOption={onOption}
        extra={extra}
      />
      {provider === 'claude' && <VendorKeys vendors={vendors} />}
      <AgentFileNote path={settings.path} machine={machineName} />
    </>
  );
};

interface IAccountsPageProps {
  machine: MachineId;
  pages: AgentPages;
  antigravity?: MachineAgent;
  onOpen: (provider: Provider) => void;
}

const cardOf = (provider: Provider, state: Loaded<AgentSettings>): AccountCard => {
  if (state.k === 'ready') return { provider, k: 'ready', settings: state.value };
  if (state.k === 'failed') return { provider, k: 'failed', text: state.text };
  return { provider, k: 'loading' };
};

const speechOf = ({ state, onSave, onRemove, retry }: ReturnType<typeof useSpeechKeys>): SpeechCards => {
  if (state.k === 'ready') return { k: 'ready', keys: state.keys, onSave, onRemove };
  if (state.k === 'failed') return { k: 'failed', text: state.text, onRetry: retry };
  return { k: 'loading' };
};

/** The other sign-ins of Codex, read once for the cards: their limits and spend go on Codex's card. */
const useCodexLoginCards = (machine: MachineId): readonly ICodexLoginCard[] => {
  const [logins, setLogins] = useState<readonly ICodexLoginCard[]>([]);
  useEffect(() => {
    let live = true;
    void loadCodexLogins(machine).then((answer) => {
      if (live && 'ok' in answer && !isRefused(answer.value)) setLogins(answer.value.logins);
    });
    return () => {
      live = false;
    };
  }, [machine]);
  return logins;
};

export const AccountsPage = ({ machine, pages, antigravity, onOpen }: IAccountsPageProps) => {
  const limits = useMachineLimits(machine);
  const spend = useAccountSpend(machine);
  const codexLogins = useCodexLoginCards(machine);
  const speech = speechOf(useSpeechKeys(machine));
  const cards = [cardOf('claude', pages.claude.state), cardOf('codex', pages.codex.state)];
  if (antigravity) cards.push({ provider: 'antigravity', k: 'native', agent: antigravity });
  return (
    <AccountsSection
      cards={cards}
      limits={limits}
      spend={spend}
      codexLogins={codexLogins}
      speech={speech}
      onOpen={onOpen}
    />
  );
};

/** The commands a CLI lists that the person's own files make: skills, not the CLI's built-ins. */
const SKILL_SOURCES: readonly string[] = ['skill', 'plugin', 'user', 'project'];

interface ISkillsPageProps {
  machine: string;
  pages: AgentPages;
  pending: Pending;
}

export const SkillsPage = ({ machine, pages, pending }: ISkillsPageProps) => {
  const [provider, setProvider] = useState<Provider>('claude');
  const [tab, setTab] = useState<ExtTab>('skills');
  const [filter, setFilter] = useState<ExtFilter>('all');
  const catalog = useCatalog(machine, provider, tab === 'skills');
  const hubEnv = useHubEnv(machine);
  const handle = pages[provider];
  const { run, pending: waiting } = pending;
  const prefix = `${provider}/${tab}`;

  let list: ExtList = { k: 'loading' };
  if (tab === 'mcp') {
    if (handle.state.k === 'ready') {
      list = {
        k: 'ready',
        items: handle.state.value.mcp.map((server): IExtension => ({
          id: server.name,
          name: server.name,
          source: t(`next.settings.skills.mcpKind.${server.kind}`),
          description: server.target,
          on: server.enabled,
          canToggle: true,
        })),
      };
    } else if (handle.state.k === 'failed') list = { k: 'failed', text: handle.state.text };
  } else if (catalog.state.k === 'ready') {
    const rules = provider === 'claude' && handle.state.k === 'ready' ? handle.state.value.rules : null;
    list = {
      k: 'ready',
      items: catalog.state.value
        .filter((item) => SKILL_SOURCES.includes(item.source))
        .map((item): IExtension => ({
          id: item.name,
          name: item.name,
          source: item.sourceLabel,
          description: item.description,
          on: rules ? skillOn(rules, item.name) : true,
          canToggle: rules !== null,
        })),
    };
  } else if (catalog.state.k === 'failed') list = { k: 'failed', text: catalog.state.text };

  const toggle = (id: string, on: boolean) => {
    const failure = t('next.settings.failed');
    if (tab === 'mcp') {
      void run(`${prefix}/${id}`, failure, () => handle.patch({ mcp: { name: id, enabled: on } }));
      return;
    }
    const rule = skillRule(id);
    void run(`${prefix}/${id}`, failure, () =>
      handle.patch((base) => {
        const rules = base.rules ?? EMPTY_RULES;
        const deny = rules.deny.filter((item) => item !== rule);
        return { rules: { ...rules, deny: on ? deny : [...deny, rule] } };
      }),
    );
  };
  const retry = tab === 'mcp' ? handle.retry : catalog.retry;

  const hub = hubEnv.state.k === 'ready' && hubEnv.state.value.enabled ? hubEnv.state.value : null;
  const hubItems = hub ? hub.items.filter((item) => (tab === 'mcp') === (item.kind === 'mcp')) : [];
  const switchOff = (id: string, value: boolean) =>
    void run(`hub/${id}`, t('next.settings.hubEnv.failed'), async () => {
      const refused = refusalOf(await switchHubEnv(machine, id, value), t('next.settings.hubEnv.failed'));
      if (refused !== null) throw new Error(refused);
      hubEnv.retry();
    });
  const removeOwn = (id: string) =>
    void run(`hub/${id}`, t('next.settings.hubEnv.removeFailed'), async () => {
      const refused = refusalOf(await removeOwnHubEnv(machine, id), t('next.settings.hubEnv.removeFailed'));
      if (refused !== null) throw new Error(refused);
      hubEnv.retry();
    });
  const addOwn = async (item: IOwnItem): Promise<string | null> => {
    const refused = refusalOf(await addOwnHubEnv(machine, item), t('next.settings.hubEnv.addFailed'));
    if (refused === null) hubEnv.retry();
    return refused;
  };

  return (
    <>
      {hub && (
        <HubEnvSection
          items={hubItems}
          canSwitch={hub.canSwitch}
          busy={busyOf(waiting, 'hub')}
          canOwn={hub.canOwn}
          kind={tab === 'mcp' ? 'mcp' : 'skill'}
          onSwitch={switchOff}
          onRemove={removeOwn}
          onAdd={addOwn}
        />
      )}
      <SkillsSection
        provider={provider}
        tab={tab}
        filter={filter}
        list={list}
        busy={busyOf(waiting, prefix)}
        onProvider={setProvider}
        onTab={setTab}
        onFilter={setFilter}
        onToggle={toggle}
        onRetry={retry}
      />
    </>
  );
};
