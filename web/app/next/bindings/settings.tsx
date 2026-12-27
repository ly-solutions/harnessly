// The redesigned 7-section Settings screen (Sinopia board #139):
// Models (with sub-pages for agents, providers, background tasks), Connections, Environment (Skills & MCP, Safe, Browser),
// App: Interface (with sub-pages for Themes, Voice, Takes, Shortcuts), Notifications,
// System: Virtual machines (with per-machine health & tools page), Advanced (Beta, Review, Extensions, Updates, Dev, Sandbox, Help, Account).
import { useEffect, useState } from 'react';
import { BrowserPage } from '@/next/bindings/settings-browser';
import { Group, MenuRow, Note } from '@/next/features/settings/rows';
import { useAgentSettings } from '@/next/bindings/settings-data';
import {
  codexMachineOf,
  isOwnOnlineMachine,
  type IProviderMachineTarget,
  mergedSettingsAgents,
  providerMachineOf,
} from '@/next/features/composer/fleet-agents';
import {
  AgentPage,
  agentMarkOfExtProvider,
  ModelsPage,
  PROVIDER_LIST,
  SkillsPage,
  useAgentPages,
  useConnectedExtProviders,
} from '@/next/bindings/settings-agents';
import {
  AppsPage,
  HostsSettingsPage,
  InterfaceSettingsPage,
  MoreSettingsPage,
  savePerson,
} from '@/next/bindings/settings-general';
import { VoicePage } from '@/next/bindings/settings-voice';
import { KeysPage } from '@/next/bindings/settings-keys';
import { NoticesPage } from '@/next/bindings/settings-notices';
import { AsksSettingsPage } from '@/next/bindings/settings-asks';
import { NotifyBotsPage } from '@/next/bindings/settings-notify-bots';
import { ConnectionsPage } from '@/next/bindings/settings-connections';
import { SafePage } from '@/next/bindings/settings-safe';
import { useSettingChanges } from '@/next/bindings/settings-changes';
import { SmartPage } from '@/next/bindings/settings-smart';
import { smartKey } from '@/next/features/settings/smart-section';
import SettingsAgent from '@/next/bindings/settings-agent';
import { TakesPage } from '@/next/bindings/settings-takes';
import { useHasExtensions } from '@/next/features/app-views/slot-pages';
import DesktopSection, { useDesktopShell } from '@/next/features/settings/desktop-section';
import { ThemesSubPage } from '@/next/features/settings/interface-page';
import SettingsShell, {
  parentSectionOf,
  type ISettingsNavChild,
} from '@/next/features/settings/settings-shell';
import { t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';
import { goTo, ROUTE, type SettingsSection } from '@/next/routes/routes';
import { DEFAULT_SETTINGS, useMe } from '@/next/stores/me';
import { TELEGRAM_BOTS_ID } from '@/next/stores/push-offer';
import { useMachines } from '@/next/stores/machines';
import { useSettingsBundle } from '@/next/stores/settings-bundle';
import Icon from '@/next/ui/icon';
import usePendingList from '@/next/ui/use-pending-list';
import { usePhone } from '@/next/ui/use-media';

/** The catalog's keys of the runtime's settings (cmd/runtime/routes_settingsctl.go). */
const RUNTIME_KEY = 'runtime.';

/** The «x minutes ago» of the machines list moves on with this clock. */
const CLOCK_MS = 60_000;

const useClock = () => {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), CLOCK_MS);
    return () => clearInterval(timer);
  }, []);
  return now;
};

const HIDDEN_OUTSIDE_DESKTOP: readonly SettingsSection[] = ['desktop'];

const SubBack = ({ label, onBack }: { label: string; onBack: () => void }) => (
  <button type="button" className="hx-set__subback" onClick={onBack}>
    <Icon name="chevron-left" size="sm" />
    <span>{label}</span>
  </button>
);

export interface ISettingsScreenProps {
  hubUrl: string | null;
  /** The machine whose files and apps the pages are about: the one the person has open. */
  machine: MachineId;
  /** The section in the address; null: the list (a wide window shows the first section beside it). */
  section: SettingsSection | null;
  /** Connections: an address to sign in to at once. */
  connect?: string;
  /** Connections / Models / Hosts: the item whose sub-page is open. */
  item?: string;
  /** The name the sidebar shows for the person. */
  name: string;
  onLearn: () => void;
  /** Escape returns to the previous screen. On a phone the list opens the drawer. */
  onLeave: () => void;
}

// Key the hook as well as the card: settings and outstanding requests belong to one VM.
const CodexMachinePage = ({
  target,
  pending,
}: {
  target: IProviderMachineTarget;
  pending: ReturnType<typeof usePendingList>;
}) => {
  const handle = useAgentSettings(target.machine, 'codex', true);
  return (
    <AgentPage
      machine={target.machine}
      machineName={target.name}
      provider="codex"
      handle={handle}
      agent={target.agent}
      models={target.agent?.models ?? []}
      pending={pending}
    />
  );
};

const SettingsScreen = ({
  hubUrl,
  machine,
  section,
  connect,
  item,
  name,
  onLearn,
  onLeave,
}: ISettingsScreenProps) => {
  const active: SettingsSection = section ?? 'models';
  // Hydrates all Settings data in one hub round-trip (instant from hub DB + IndexedDB).
  useSettingsBundle(machine);
  const machines = useMachines();
  const me = useMe();
  const now = useClock();
  const pending = usePendingList();
  const selected = active === 'codex' ? codexMachineOf(item ?? machine, machines) : null;
  const settingsMachine = selected?.machine ?? machine;
  const changes = useSettingChanges(settingsMachine, now);
  const hasExtensions = useHasExtensions(machine);
  const phone = usePhone();
  // «Приложение» is Harnessly Desktop's own: a browser (and the page until the shell answers) does not list it.
  const desktop = useDesktopShell();
  const claudeTarget = providerMachineOf('claude', machine, machines);
  const codexTarget = providerMachineOf('codex', machine, machines);
  const antigravityTarget = providerMachineOf('antigravity', machine, machines);
  const targetOf = (provider: (typeof PROVIDER_LIST)[number]) =>
    provider === 'claude' ? claudeTarget : provider === 'codex' ? codexTarget : antigravityTarget;
  const antigravity = antigravityTarget.agent;
  const pages = useAgentPages(
    {
      claude: claudeTarget.machine,
      codex: codexTarget.machine,
      antigravity: antigravityTarget.machine,
    },
    {
      claude: active === 'claude' || active === 'models' || active === 'env',
      codex: active === 'models' || active === 'env',
      antigravity: antigravity?.status === 'ready' && active === 'antigravity',
    },
  );
  const extProviders = useConnectedExtProviders(
    machine,
    parentSectionOf(active) === 'models' || section === null,
  );

  const modelsOf = (provider: (typeof PROVIDER_LIST)[number]) => targetOf(provider).agent?.models ?? [];
  const fleetAgents = mergedSettingsAgents(machine, machines);

  const settings = me.k === 'ready' ? me.me.settings : DEFAULT_SETTINGS;

  const lit = Object.keys(changes.marks);
  const changedSections: SettingsSection[] = [];
  if (lit.some((key) => key.startsWith(smartKey('')))) changedSections.push('smart');
  if (lit.some((key) => key.startsWith(RUNTIME_KEY))) changedSections.push('hosts');

  // Left-nav collapsible children under «Модели» (Sinopia board #139)
  const modelKids: ISettingsNavChild[] = [
    { id: 'claude', label: 'Claude Code', section: 'claude', agent: 'claude' },
    { id: 'codex', label: 'Codex', section: 'codex', agent: 'codex' },
    ...(antigravity
      ? [{ id: 'antigravity', label: 'Antigravity', section: 'antigravity' as const, agent: 'antigravity' }]
      : []),
    { id: 'chatgpt', label: 'ChatGPT', section: 'models', item: 'chatgpt', agent: 'codex' },
    ...extProviders.map((p) => {
      const mark = agentMarkOfExtProvider(p.preset, p.name);
      return {
        id: `ext-${p.id}`,
        label: p.name,
        section: 'models' as const,
        item: `ext-${p.id}`,
        agent: mark,
        badge: mark ? undefined : p.name.trim().slice(0, 1).toUpperCase() || '?',
      };
    }),
    {
      id: 'add-model',
      label: t('next.settings.nav.addModel'),
      section: 'models',
      item: 'add',
      icon: 'plus',
      isAdd: true,
    },
    {
      id: 'smart',
      label: t('next.settings.section.smart'),
      section: 'smart',
      icon: 'zap',
      dividerBefore: true,
    },
  ];

  // Left-nav collapsible children under «Виртуальные машины»
  const hostKids: ISettingsNavChild[] = [
    ...(machines ?? []).map((m) => ({
      id: `host-${m.machine.id}`,
      label: m.machine.name,
      section: 'hosts' as const,
      item: m.machine.id,
      icon: 'server',
    })),
    {
      id: 'add-host',
      label: t('next.settings.nav.addHost'),
      section: 'hosts',
      item: 'add',
      icon: 'plus',
      isAdd: true,
    },
  ];

  const openSection = (next: SettingsSection, nextItem?: string) =>
    goTo(
      nextItem
        ? { kind: ROUTE.settings, section: next, item: nextItem }
        : { kind: ROUTE.settings, section: next },
    );

  const openModels = () => openSection('models');
  const openLook = () => openSection('look');
  const openHosts = () => openSection('hosts');

  const onBack = () => {
    if (active === 'connections' && item) return openSection('connections');
    if (active === 'models' && item) return openModels();
    if (active === 'hosts' && item) return openHosts();
    if (active === 'codex' && item) return openSection('hosts', item);
    if (active === 'claude' || active === 'codex' || active === 'antigravity' || active === 'smart')
      return openModels();
    if (active === 'themes' || active === 'voice' || active === 'takes' || active === 'keys')
      return openLook();
    goTo({ kind: ROUTE.settings, section: null });
  };

  // Custom page title for item sub-pages
  let pageTitle: string | undefined;
  if (active === 'hosts' && item && item !== 'add') {
    const found = machines?.find((m) => m.machine.id === item);
    if (found) pageTitle = found.machine.name;
  } else if (active === 'models' && item && item !== 'add') {
    if (item.startsWith('ext-')) {
      const extId = item.slice(4);
      const found = extProviders.find((p) => p.id === extId);
      pageTitle = found?.name ?? t('next.settings.models.catProviders');
    } else if (item.startsWith('add-')) {
      const preset = item.slice(4);
      const titles: Record<string, string> = {
        deepseek: 'DeepSeek',
        openrouter: 'OpenRouter',
        xai: 'xAI Grok',
        'kimi-code': 'Kimi',
        glm: 'Z.AI GLM',
        mistral: 'Mistral',
        qwen: 'Qwen',
        gemini: 'Google Gemini',
        local: 'Ollama / LM Studio',
        custom: t('next.extProviders.custom'),
      };
      pageTitle = titles[preset] ?? t('next.settings.models.catProviders');
    } else if (item === 'providers') pageTitle = t('next.settings.models.catProviders');
    else if (item === 'media') pageTitle = t('next.settings.models.catVoiceMedia');
    else if (item === 'own') pageTitle = t('next.settings.models.catOwn');
    else if (item === 'chatgpt') pageTitle = 'ChatGPT';
  }

  let body = null;
  if (active === 'models')
    body = (
      <ModelsPage
        machine={machine}
        agents={fleetAgents}
        extProviders={extProviders}
        item={item}
        dayStartHour={settings.dayStartHour}
        dayStartBusy={pending.pending.has('dayStartHour')}
        limitReset={settings.limitReset}
        limitResetBusy={pending.pending.has('limitReset')}
        onDayStartHour={(dayStartHour) =>
          void pending.run('dayStartHour', t('next.settings.failed'), () => savePerson({ dayStartHour }))
        }
        onLimitReset={(limitReset) =>
          void pending.run('limitReset', t('next.settings.failed'), () => savePerson({ limitReset }))
        }
        onOpenAgent={(provider) =>
          openSection(provider, provider === 'codex' ? codexTarget.machine : undefined)
        }
        onOpenSmart={() => openSection('smart')}
        onOpenItem={(nextItem) => openSection('models', nextItem)}
      />
    );
  else if (active === 'codex') {
    const choices = (machines ?? []).filter(isOwnOnlineMachine).map(({ machine: vm }) => {
      const status = vm.agents.find((agent) => agent.provider === 'codex')?.status;
      return {
        value: vm.id,
        label: vm.name,
        sub:
          status === 'login-required'
            ? t('next.settings.accounts.off')
            : status === 'missing'
              ? t('next.settings.agent.missing')
              : status === 'ready'
                ? t('next.settings.apps.ready')
                : null,
      };
    });
    body = (
      <>
        <Group>
          <MenuRow
            label={t('next.settings.navGroup.machine')}
            hint={t('next.settings.agentPage.codexMachine')}
            value={selected?.machine ?? null}
            choices={choices}
            off={choices.length === 0}
            onPick={(id) => {
              if (typeof id === 'string') openSection('codex', id);
            }}
          />
        </Group>
        {selected ? (
          <CodexMachinePage key={selected.machine} target={selected} pending={pending} />
        ) : (
          machines && <Note>{t('next.settings.machines.off')}</Note>
        )}
      </>
    );
  } else if (active === 'claude' || active === 'antigravity') {
    const providerTarget = targetOf(active);
    body = (
      <AgentPage
        key={`${active}:${providerTarget.machine}`}
        machine={providerTarget.machine}
        provider={active}
        handle={pages[active]}
        machineName={providerTarget.name}
        models={modelsOf(active)}
        pending={pending}
        agent={providerTarget.agent}
        antigravity={antigravity}
      />
    );
  } else if (active === 'smart')
    body = (
      <SmartPage
        machine={machine}
        changes={changes}
        now={now}
        agentModels={{
          claude: modelsOf('claude'),
          codex: modelsOf('codex'),
          antigravity: modelsOf('antigravity'),
        }}
      />
    );
  else if (active === 'connections')
    body = (
      <>
        <ConnectionsPage machine={machine} start={connect} item={item ?? null} />
        {!item && <AppsPage machine={machine} />}
      </>
    );
  else if (active === 'env')
    body = (
      <>
        <SkillsPage machine={machine} pages={pages} pending={pending} />
        <h2 className="hx-set__sech">{t('next.settings.section.safe')}</h2>
        <SafePage machine={machine} now={now} />
        <h2 className="hx-set__sech">{t('next.settings.section.browser')}</h2>
        <BrowserPage machine={machine} now={now} hideSandbox />
      </>
    );
  else if (active === 'look')
    body = (
      <InterfaceSettingsPage
        machine={machine}
        pending={pending}
        onOpenSub={(sub) => openSection(sub)}
        onOpenChatGpt={() => openSection('models', 'chatgpt')}
      />
    );
  else if (active === 'themes') body = <ThemesSubPage onBack={openLook} />;
  else if (active === 'voice')
    body = (
      <>
        <SubBack label={t('next.settings.section.look')} onBack={openLook} />
        <VoicePage machine={machine} />
      </>
    );
  else if (active === 'takes')
    body = (
      <>
        <SubBack label={t('next.settings.section.look')} onBack={openLook} />
        <TakesPage now={now} />
      </>
    );
  else if (active === 'keys')
    body = (
      <>
        <SubBack label={t('next.settings.section.look')} onBack={openLook} />
        <KeysPage pending={pending} />
      </>
    );
  else if (active === 'notifications')
    body = (
      <>
        <NoticesPage />
        <div id={TELEGRAM_BOTS_ID}>
          <NotifyBotsPage machine={machine} />
        </div>
        <AsksSettingsPage machine={machine} />
      </>
    );
  else if (active === 'desktop') body = <DesktopSection />;
  else if (active === 'hosts')
    body = (
      <HostsSettingsPage
        hubUrl={hubUrl}
        machine={machine}
        item={item}
        now={now}
        pending={pending}
        changes={changes}
        onOpenHost={(id) => openSection('hosts', id)}
        onBack={openHosts}
        onOpenAgent={(provider) => openSection(provider, provider === 'codex' ? item : undefined)}
      />
    );
  else body = <MoreSettingsPage machine={machine} name={name} phone={phone} hasExtensions={hasExtensions} />;

  return (
    <SettingsShell
      section={active}
      item={item}
      pageOpen={section !== null}
      title={pageTitle}
      hideTitle={active === 'hosts' && pageTitle !== undefined}
      hidden={desktop ? undefined : HIDDEN_OUTSIDE_DESKTOP}
      changed={changedSections}
      modelKids={modelKids}
      hostKids={hostKids}
      hubUrl={hubUrl}
      onPick={openSection}
      onBack={onBack}
      onLearn={onLearn}
      onLeave={onLeave}
      island={
        active === 'codex' && !selected ? undefined : (
          <SettingsAgent key={settingsMachine} machine={settingsMachine} changes={changes} />
        )
      }
    >
      {body}
    </SettingsShell>
  );
};

export default SettingsScreen;
