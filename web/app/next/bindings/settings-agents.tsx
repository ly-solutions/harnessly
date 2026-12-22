// The Settings pages that are about the agent CLIs on the machine: one CLI's own page, «Models and keys», and
// «Skills and MCP». They read the CLIs' files through the runtime and write one change at a time; a row shows the old
// value until the machine has taken the new one.
import {
  AccountLimits,
  ANTIGRAVITY_POOL,
  antigravityUsage,
  OtherMachinesLimits,
} from '@/next/bindings/account-limits';
import { refreshLimits, useKnownLimits, useMachineLimits } from '@/next/bindings/use-limits';
import { useCallback, useEffect, useState } from 'react';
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
import { CodexAccountUsage, CodexLogins } from '@/next/bindings/settings-codex-logins';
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
import GptSwitch from '@/next/features/providers/gpt-switch';
import { SPEECH_KEYS } from '@/next/features/providers/speech-keys';
import SpeechKeyCards from '@/next/features/providers/speech-cards';
import ChatGptSettings from '@/next/features/chatgpt/settings-card';
import { ExtProvidersPage } from '@/next/bindings/settings-ext-providers';
import { loadExtProviders, type IExtProvider } from '@/next/features/settings/ext-providers-api';
import ModelsHubSection, {
  agentSummary,
  type IConnectedModelRow,
  type IModelCatalogTile,
  type IQuickBgFeature,
} from '@/next/features/settings/models-hub-section';
import Icon from '@/next/ui/icon';
import type { LimitResetSettings } from '@/next/stores/me';
import { connectedOptions } from '@/next/features/settings/connection-defaults';
import AgentSection from '@/next/features/settings/agent-section';
import { AgentAccount, AgentFileNote } from '@/next/features/settings/agent-account';
import { AntigravityAccount } from '@/next/features/settings/antigravity-account';
import { CodexResets } from '@/next/features/limits/codex-resets';
import { useResetNews } from '@/next/stores/codex-resets';
import ProviderCard, { PROVIDER_CARD_STATE } from '@/next/features/limits/provider-card';
import { useMachineInstall } from '@/next/bindings/use-machine-install';
import { OWN_ACCOUNT, spendKey } from '@/next/features/limits/card-model';
import { profileLimitsOf } from '@/next/features/limits/model';
import { EnvGroup, RulesGroup } from '@/next/features/settings/rules-groups';
import {
  EMPTY_RULES,
  skillOn,
  skillRule,
  withRule,
  withoutRule,
  type RuleKind,
} from '@/next/features/settings/rules';
import { FormError, Group, Note, SetButton } from '@/next/features/settings/rows';
import SkillsSection, {
  type ExtFilter,
  type ExtList,
  type ExtTab,
  type IExtension,
} from '@/next/features/settings/skills-section';
import { plural, t } from '@/next/i18n';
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
import { patchBundleExtProviders, useSettingsBundle } from '@/next/stores/settings-bundle';
import usePendingList from '@/next/ui/use-pending-list';
import { Skeleton } from '@/next/ui/skeleton';
import Swap from '@/next/ui/swap';

type Provider = WireProvider;

export type Pending = ReturnType<typeof usePendingList>;
export const PROVIDER_LIST = ['claude', 'codex', 'antigravity'] as const satisfies readonly Provider[];

/** The settings of every agent CLI; each is read only while a page that needs it is open. */
export const useAgentPages = (
  machine: string | Readonly<Record<Provider, string>>,
  needs: Readonly<Record<Provider, boolean>>,
) => {
  const of = (p: Provider) => (typeof machine === 'string' ? machine : machine[p]);
  return {
    claude: useAgentSettings(of('claude'), 'claude', needs.claude),
    codex: useAgentSettings(of('codex'), 'codex', needs.codex),
    antigravity: useAgentSettings(of('antigravity'), 'antigravity', needs.antigravity),
  };
};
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
  agent?: MachineAgent;
  antigravity?: MachineAgent;
}

export const AgentPage = (props: IAgentPageProps) => {
  const { state } = props.handle;
  const isAntigravity = props.provider === 'antigravity';
  const known = useKnownLimits(isAntigravity ? props.machine : null);
  const agyLimits = known?.antigravity ?? null;
  const installer = useMachineInstall(props.machine);
  const installId = `install:${props.provider}`;
  const installing = installer.installing.has(installId);
  const installError = installer.errors[installId] ?? null;
  const onInstall = () =>
    void installer.install(installId, {
      onDone: () => props.handle.retry(),
    });
  const missingNonAntigravity = !isAntigravity && props.agent?.status === 'missing';
  const displayName = props.provider === 'claude' ? 'Claude Code' : 'Codex';
  return (
    <>
      {isAntigravity && (
        <AntigravityAccount
          agent={props.antigravity}
          limits={agyLimits}
          usage={
            <AccountLimits
              machine={props.machine}
              account="antigravity"
              limits={antigravityUsage(agyLimits)}
              loading={known === undefined}
              pool={ANTIGRAVITY_POOL}
            />
          }
          installing={installing}
          installError={installError}
          onInstall={onInstall}
        />
      )}
      {missingNonAntigravity && (
        <>
          <Group title={t('next.settings.agentPage.account')} card="hx-pcards hx-apage__account">
            <ProviderCard
              logo={<i className="hx-agent" data-agent={props.provider} aria-hidden="true" />}
              name={displayName}
              sub={t('next.settings.agent.missing')}
              state={PROVIDER_CARD_STATE.off}
              side={
                <SetButton tone="primary" icon="download" busy={installing} onClick={onInstall}>
                  {installing ? t('next.settings.installing') : t('next.settings.install')}
                </SetButton>
              }
              accounts={[]}
            />
          </Group>
          {installError && <FormError>{installError}</FormError>}
        </>
      )}
      {(!isAntigravity || props.antigravity?.status === 'ready') &&
        !missingNonAntigravity &&
        (state.k === 'failed' ? (
          <Failed text={state.text} onRetry={props.handle.retry} />
        ) : (
          <Swap ready={state.k === 'ready'} skeleton={<Skeleton className="hx-set__sk" />}>
            {state.k === 'ready' && <AgentLoaded {...props} settings={state.value} />}
          </Swap>
        ))}
      {/* Google's models by a key of AI Studio sit beside its CLI: the Gemini tile opens this one page for both. */}
      {isAntigravity && <ExtProvidersPage machine={props.machine} focusPreset="gemini" />}
      <OtherMachinesLimits machine={props.machine} of={{ provider: props.provider }} />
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
  agent,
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
  const { retry } = handle;
  // A new sign-in: who it is, and what the new account has left.
  const onSignedIn = useCallback(() => {
    retry();
    void refreshLimits(machine, [provider]).catch(() => undefined);
  }, [retry, machine, provider]);
  const credentials = useAgentCredentials(machine, provider, settings, onSignedIn);
  const vendors = vendorsOf(useProviders(machine));
  const known = useKnownLimits(machine);
  const limits = known ?? null;
  const resets = useResetNews(provider === 'codex');
  const spend = useAccountSpend(machine);
  const key = (name: string) => `${provider}/${name}`;
  const onOption = (option: AgentOptionKey, value: AgentOptionValue) =>
    void run(key(option), t('next.settings.failed'), () =>
      handle.patch({ options: [{ key: option, value }] }),
    );
  const rulesBusy = waiting.has(key('rules'));
  const envBusy = waiting.has(key('env'));

  const gpt = provider === 'codex' && vendors.k === 'ready' ? gptOf(vendors) : null;
  const primaryExtra = gpt ? (
    <div className="hx-apage__row">
      <GptSwitch
        quiet
        icon="arrow-left-right"
        preset={gpt.preset}
        ready={settings.account.signedIn && settings.account.method === 'subscription'}
        onSwitch={gpt.onSwitch}
      />
    </div>
  ) : undefined;

  const extra = (
    <>
      {provider !== 'antigravity' && (
        <AgentConnection
          settings={settings}
          busy={waiting.has(key('baseUrl'))}
          gpt={null}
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
      {provider === 'claude' && settings.rules && (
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
              run(key('env'), t('next.settings.failed'), () =>
                handle.patch({ envSet: [{ key: name, value }] }),
              )
            }
            onRemove={(name) =>
              run(key('env'), t('next.settings.failed'), () => handle.patch({ envUnset: [name] }))
            }
          />
        </>
      )}
      {provider === 'claude' && (
        <VendorKeys
          vendors={vendors}
          limits={limits}
          usage={(preset) => (
            <AccountLimits
              machine={machine}
              account={preset}
              limits={limits ? profileLimitsOf(limits, preset) : null}
              loading={known === undefined}
            />
          )}
        />
      )}
    </>
  );

  return (
    <>
      {provider !== 'antigravity' && (
        <AgentAccount
          usage={
            provider === 'codex' ? (
              <CodexAccountUsage machine={machine} known={known} />
            ) : (
              <AccountLimits
                machine={machine}
                account={provider}
                limits={limits?.[provider] ?? null}
                loading={known === undefined}
              />
            )
          }
          settings={settings}
          credentials={credentials}
          limits={limits?.[provider] ?? null}
          spend={spend?.get(spendKey(provider, OWN_ACCOUNT)) ?? null}
        />
      )}
      {provider === 'codex' && <CodexLogins machine={machine} />}
      {provider === 'codex' && <CodexResets news={resets} />}
      <AgentSection
        settings={{ ...settings, options: connectedOptions(settings, agent) }}
        models={models}
        busy={busyOf(waiting, provider)}
        onOption={onOption}
        primaryExtra={primaryExtra}
        extra={extra}
      />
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

/** External API providers currently connected on this machine (used in the Models overview and sidebar). */
export const useConnectedExtProviders = (machine: MachineId, enabled = true): readonly IExtProvider[] => {
  const bundle = useSettingsBundle(machine);
  const [read, setRead] = useState<{ machine: MachineId; providers: readonly IExtProvider[] } | null>(null);
  const hasBundled = bundle?.extProviders != null;
  useEffect(() => {
    if (!enabled || hasBundled) return;
    let live = true;
    void loadExtProviders(machine).then((res) => {
      if (live && 'ok' in res && !isRefused(res.value)) {
        patchBundleExtProviders(machine, res.value);
        setRead({ machine, providers: res.value.providers });
      }
    });
    return () => {
      live = false;
    };
  }, [machine, enabled, hasBundled]);
  if (bundle?.extProviders) return bundle.extProviders.providers;
  return read?.machine === machine ? read.providers : [];
};

/** Maps an external provider preset or display name to a known `.hx-agent[data-agent=...]` mark from shell.css. */
export const agentMarkOfExtProvider = (preset?: string, name?: string): string | undefined => {
  const raw = `${preset ?? ''} ${name ?? ''}`.toLowerCase();
  if (raw.includes('claude') || raw.includes('anthropic')) return 'claude';
  if (raw.includes('codex') || raw.includes('openai')) return 'codex';
  if (raw.includes('gemini')) return 'gemini';
  if (raw.includes('kimi') || raw.includes('moonshot')) return 'kimi';
  if (raw.includes('qwen') || raw.includes('dashscope')) return 'qwen';
  if (raw.includes('glm') || raw.includes('zhipu') || raw.includes('z.ai') || raw.includes('bigmodel'))
    return 'glm';
  if (raw.includes('grok') || raw.includes('xai')) return 'grok';
  if (raw.includes('deepseek')) return 'deepseek';
  if (raw.includes('openrouter')) return 'openrouter';
  if (raw.includes('mistral')) return 'mistral';
  if (raw.includes('groq')) return 'groq';
  if (raw.includes('ollama') || raw.includes('local') || raw.includes('lm studio')) return 'ollama';
  if (preset === 'custom') return 'own';
  return undefined;
};

export interface IModelsPageProps {
  machine: MachineId;
  agents: readonly MachineAgent[];
  extProviders: readonly IExtProvider[];
  item?: string;
  dayStartHour: number;
  dayStartBusy?: boolean;
  limitReset: LimitResetSettings;
  limitResetBusy?: boolean;
  onDayStartHour: (hour: number) => void;
  onLimitReset: (next: LimitResetSettings) => void;
  onOpenAgent: (provider: Provider) => void;
  onOpenSmart: () => void;
  onOpenItem: (item?: string) => void;
}

export const ModelsPage = ({
  machine,
  agents,
  extProviders,
  item,
  dayStartHour,
  dayStartBusy = false,
  limitReset,
  limitResetBusy = false,
  onDayStartHour,
  onLimitReset,
  onOpenAgent,
  onOpenSmart,
  onOpenItem,
}: IModelsPageProps) => {
  const speech = speechOf(useSpeechKeys(machine));
  const bundle = useSettingsBundle(machine);
  const installer = useMachineInstall(machine);

  useEffect(() => {
    if (item === 'add') {
      document
        .getElementById('hx-settings-add-model')
        ?.scrollIntoView({ behavior: 'smooth', block: 'start' });
    }
  }, [item]);

  if (item?.startsWith('ext-')) {
    const focusId = item.slice(4);
    return (
      <>
        <button type="button" className="hx-set__subback" onClick={() => onOpenItem(undefined)}>
          <Icon name="chevron-left" size="sm" />
          <span>{t('next.settings.section.models')}</span>
        </button>
        <ExtProvidersPage key={focusId} machine={machine} focusId={focusId} />
      </>
    );
  }

  if (item?.startsWith('add-')) {
    const focusPreset = item.slice(4);
    return (
      <>
        <button type="button" className="hx-set__subback" onClick={() => onOpenItem(undefined)}>
          <Icon name="chevron-left" size="sm" />
          <span>{t('next.settings.section.models')}</span>
        </button>
        <ExtProvidersPage key={focusPreset} machine={machine} focusPreset={focusPreset} />
      </>
    );
  }

  if (item === 'providers' || item === 'own') {
    return (
      <>
        <button type="button" className="hx-set__subback" onClick={() => onOpenItem(undefined)}>
          <Icon name="chevron-left" size="sm" />
          <span>{t('next.settings.section.models')}</span>
        </button>
        <ExtProvidersPage machine={machine} />
      </>
    );
  }

  if (item === 'media') {
    return (
      <>
        <button type="button" className="hx-set__subback" onClick={() => onOpenItem(undefined)}>
          <Icon name="chevron-left" size="sm" />
          <span>{t('next.settings.section.models')}</span>
        </button>
        <SpeechKeyCards cards={speech} />
        <ChatGptSettings machine={machine} />
      </>
    );
  }

  if (item === 'chatgpt') {
    return (
      <>
        <button type="button" className="hx-set__subback" onClick={() => onOpenItem(undefined)}>
          <Icon name="chevron-left" size="sm" />
          <span>{t('next.settings.section.models')}</span>
        </button>
        <ChatGptSettings machine={machine} />
      </>
    );
  }

  const byProv = (p: Provider) => agents.find((a) => a.provider === p);
  const connectedRowOf = (p: Provider, found: MachineAgent | undefined): IConnectedModelRow => {
    const sum = agentSummary(found, p);
    const missing = !found || found.status === 'missing';
    const installId = `install:${p}`;
    return {
      id: p,
      agent: p,
      ...sum,
      installing: installer.installing.has(installId),
      onInstall: missing ? () => void installer.install(installId) : undefined,
      onOpen: () => onOpenAgent(p),
    };
  };
  const connected: IConnectedModelRow[] = (['claude', 'codex'] as const).map((p) =>
    connectedRowOf(p, byProv(p)),
  );
  const ag = byProv('antigravity');
  if (ag) {
    connected.push(connectedRowOf('antigravity', ag));
  }
  for (const ext of extProviders) {
    connected.push({
      id: `ext-${ext.id}`,
      label: ext.name,
      summary: ext.models.length > 0 ? plural(ext.models.length, 'next.extProviders.models') : ext.baseUrl,
      tone: 'ok',
      status: 'API',
      agent: agentMarkOfExtProvider(ext.preset, ext.name),
      icon: 'cpu',
      onOpen: () => onOpenItem(`ext-${ext.id}`),
    });
  }

  const hasPreset = (id: string) => extProviders.some((p) => p.preset === id);
  const hasMark = (mark: string) =>
    extProviders.some((p) => agentMarkOfExtProvider(p.preset, `${p.name} ${p.baseUrl}`) === mark);
  const tiles: IModelCatalogTile[] = [
    {
      id: 'anthropic',
      label: 'Claude Code',
      category: 'providers',
      agent: 'claude',
      connected: byProv('claude')?.status === 'ready',
      onOpen: () => onOpenAgent('claude'),
    },
    {
      id: 'openai',
      label: 'Codex',
      category: 'providers',
      agent: 'codex',
      connected: byProv('codex')?.status === 'ready',
      onOpen: () => onOpenAgent('codex'),
    },
    {
      id: 'chatgpt',
      label: 'ChatGPT',
      category: 'providers',
      agent: 'codex',
      onOpen: () => onOpenItem('chatgpt'),
    },
    {
      id: 'google',
      label: 'Google Gemini',
      category: 'providers',
      agent: 'gemini',
      connected: ag?.status === 'ready' || hasMark('gemini'),
      onOpen: () => (ag ? onOpenAgent('antigravity') : onOpenItem('add-gemini')),
    },
    {
      id: 'kimi',
      label: 'Kimi',
      category: 'providers',
      agent: 'kimi',
      connected: hasPreset('kimi') || hasPreset('kimi-code') || hasMark('kimi'),
      onOpen: () => onOpenItem('add-kimi-code'),
    },
    {
      id: 'glm',
      label: 'Z.AI GLM',
      category: 'providers',
      agent: 'glm',
      connected: hasPreset('glm') || hasPreset('glm-cn') || hasMark('glm'),
      onOpen: () => onOpenItem('add-glm'),
    },
    {
      id: 'grok',
      label: 'Grok',
      category: 'providers',
      agent: 'grok',
      connected: hasPreset('xai') || hasMark('grok'),
      onOpen: () => onOpenItem('add-xai'),
    },
    {
      id: 'deepseek',
      label: 'DeepSeek',
      category: 'providers',
      agent: 'deepseek',
      connected: hasPreset('deepseek') || hasMark('deepseek'),
      onOpen: () => onOpenItem('add-deepseek'),
    },
    {
      id: 'qwen',
      label: 'Qwen Cloud',
      category: 'providers',
      agent: 'qwen',
      connected: hasPreset('qwen') || hasPreset('qwen-cloud') || hasMark('qwen'),
      onOpen: () => onOpenItem('add-qwen'),
    },
    {
      id: 'openrouter',
      label: 'OpenRouter',
      category: 'providers',
      agent: 'openrouter',
      connected: hasPreset('openrouter') || hasMark('openrouter'),
      onOpen: () => onOpenItem('add-openrouter'),
    },
    {
      id: 'mistral',
      label: 'Mistral',
      category: 'providers',
      agent: 'mistral',
      connected: hasPreset('mistral') || hasMark('mistral'),
      onOpen: () => onOpenItem('add-mistral'),
    },
    {
      id: 'speech',
      label: t('next.settings.speech.title'),
      category: 'media',
      icon: 'mic',
      connected: speech.k === 'ready' && SPEECH_KEYS.some((id) => speech.keys[id].configured),
      onOpen: () => onOpenItem('media'),
    },
    {
      id: 'local',
      label: t('next.settings.models.ownLocal'),
      category: 'own',
      agent: 'ollama',
      connected: hasPreset('local') || hasMark('ollama'),
      onOpen: () => onOpenItem('add-local'),
    },
    {
      id: 'custom',
      label: t('next.settings.models.ownCustom'),
      category: 'own',
      icon: 'server',
      connected: hasPreset('custom'),
      onOpen: () => onOpenItem('add-custom'),
    },
  ];

  const bgFeatures: IQuickBgFeature[] = (bundle?.smart?.features ?? []).map((f) => {
    let assigned = t('next.settings.smart.asNow');
    if (f.choice) {
      if (f.choice.provider === 'off') assigned = t('next.settings.smart.off');
      else {
        const prov = bundle?.smart?.providers.find((p) => p.id === f.choice?.provider);
        assigned = f.choice.model
          ? `${prov?.name ?? f.choice.provider} · ${f.choice.model}`
          : (prov?.name ?? f.choice.provider);
      }
    }
    return { id: f.id, title: f.title, description: f.description, assigned };
  });

  return (
    <ModelsHubSection
      connected={connected}
      tiles={tiles}
      dayStartHour={dayStartHour}
      dayStartBusy={dayStartBusy}
      limitReset={limitReset}
      limitResetBusy={limitResetBusy}
      bgFeatures={bgFeatures}
      onDayStartHour={onDayStartHour}
      onLimitReset={onLimitReset}
      onOpenSmart={onOpenSmart}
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
