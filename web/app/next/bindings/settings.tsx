// The Settings screen (the design's «Настройки»): the person's and the machine's settings in three groups of sections. Each page
// works on what is really there — the person's settings record, the CLIs' own files on the machine, the fleet's list,
// the apps the machine reads — and says plainly what it cannot change from here.
import { BrowserPage } from '@/next/bindings/settings-browser';
import { useEffect, useState } from 'react';
import {
  AgentPage,
  AccountsPage,
  PROVIDER_LIST,
  SkillsPage,
  useAgentPages,
} from '@/next/bindings/settings-agents';
import {
  AppearancePage,
  AppsPage,
  BetaPage,
  GeneralPage,
  MachinesPage,
} from '@/next/bindings/settings-general';
import { DesignPage } from '@/next/bindings/settings-design';
import { VoicePage } from '@/next/bindings/settings-voice';
import { KeysPage } from '@/next/bindings/settings-keys';
import { NoticesPage } from '@/next/bindings/settings-notices';
import { AsksSettingsPage } from '@/next/bindings/settings-asks';
import { NotifyBotsPage } from '@/next/bindings/settings-notify-bots';
import { PeersPage } from '@/next/bindings/settings-peers';
import { ConnectionsPage } from '@/next/bindings/settings-connections';
import { SafePage } from '@/next/bindings/settings-safe';
import { useSettingChanges } from '@/next/bindings/settings-changes';
import { ExtProvidersPage } from '@/next/bindings/settings-ext-providers';
import ChatGptSettings from '@/next/features/chatgpt/settings-card';
import VoiceLiveSettings from '@/next/features/voice-live/settings';
import { SmartPage } from '@/next/bindings/settings-smart';
import { smartKey } from '@/next/features/settings/smart-section';
import SettingsAgent from '@/next/bindings/settings-agent';
import { TakesPage } from '@/next/bindings/settings-takes';
import { PluginsPage } from '@/next/bindings/settings-plugins';
import { ExtensionsPage, useHasExtensions } from '@/next/features/app-views/slot-pages';
import SettingsShell from '@/next/features/settings/settings-shell';
import DevSection from '@/next/features/devmode/dev-section';
import { t } from '@/next/i18n';
import { appConfig } from '@/platform/config';
import type { MachineId } from '@/next/protocol/v2';
import { goTo, ROUTE, type SettingsSection } from '@/next/routes/routes';
import { TELEGRAM_BOTS_ID } from '@/next/stores/push-offer';
import { useMachine } from '@/next/stores/machines';
import usePendingList from '@/next/ui/use-pending-list';
import { usePhone } from '@/next/ui/use-media';

/** The catalog's keys of the runtime's settings, which «Основные» shows (cmd/runtime/routes_settingsctl.go). */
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

export interface ISettingsScreenProps {
  /** The machine whose files and apps the pages are about: the one the person has open. */
  machine: MachineId;
  /** The section in the address; null: the list (a wide window shows the first section beside it). */
  section: SettingsSection | null;
  /** Connections: an address to sign in to at once. */
  connect?: string;
  /** Connections: the service whose page is open. */
  item?: string;
  /** The name the sidebar shows for the person. */
  name: string;
  /** A phone: the list's way out of Settings opens the sidebar, the chats (as the ChatGPT screen's back does). */
  onOpenDrawer: () => void;
}

const SettingsScreen = ({ machine, section, connect, item, name, onOpenDrawer }: ISettingsScreenProps) => {
  const active = section ?? 'general';
  const view = useMachine(machine);
  const now = useClock();
  const pending = usePendingList();
  const changes = useSettingChanges(machine, now);
  const hasExtensions = useHasExtensions(machine);
  // The developer mode is a computer's: a phone's list leaves it out.
  const phone = usePhone();
  const antigravity = view?.machine.agents.find((agent) => agent.provider === 'antigravity');
  const pages = useAgentPages(machine, {
    claude: active === 'claude' || active === 'accounts' || active === 'skills',
    codex: active === 'codex' || active === 'accounts' || active === 'skills',
    antigravity: antigravity?.status === 'ready' && active === 'antigravity',
  });

  const machineName = view?.machine.name ?? machine;
  const modelsOf = (provider: (typeof PROVIDER_LIST)[number]) =>
    view?.machine.agents.find((agent) => agent.provider === provider)?.models ?? [];
  // The agent's pages say where their file is and on which machine at their foot (AgentPage), not in the lead.
  const lead =
    active === 'connections' && appConfig().features['unified-connections'] === true
      ? t('next.connections.accounts.lead')
      : t(`next.settings.lead.${active}`);

  // Where an agent has just changed something: «Умные функции» for a feature's model, «Основные» for the runtime's.
  const lit = Object.keys(changes.marks);
  const changedSections: SettingsSection[] = [];
  if (lit.some((key) => key.startsWith(smartKey('')))) changedSections.push('smart');
  if (lit.some((key) => key.startsWith(RUNTIME_KEY))) changedSections.push('general');

  let body = null;
  if (active === 'general')
    body = <GeneralPage machine={machine} name={name} pending={pending} changes={changes} />;
  else if (active === 'appearance') body = <AppearancePage machine={machine} pending={pending} />;
  else if (active === 'keys') body = <KeysPage pending={pending} />;
  else if (active === 'voice') body = <VoicePage machine={machine} />;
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
  else if (active === 'browser') body = <BrowserPage machine={machine} now={now} />;
  else if (active === 'safe') body = <SafePage machine={machine} now={now} />;
  else if (active === 'takes') body = <TakesPage now={now} />;
  else if (active === 'accounts')
    body = (
      <>
        <AccountsPage
          machine={machine}
          pages={pages}
          antigravity={antigravity}
          onOpen={(provider) => goTo({ kind: ROUTE.settings, section: provider })}
        />
        <ChatGptSettings machine={machine} />
        <VoiceLiveSettings machine={machine} />
        <ExtProvidersPage machine={machine} />
      </>
    );
  else if (active === 'smart')
    body = (
      <SmartPage
        machine={machine}
        changes={changes}
        now={now}
        agentModels={{ claude: modelsOf('claude'), codex: modelsOf('codex') }}
      />
    );
  else if (active === 'claude' || active === 'codex' || active === 'antigravity')
    body = (
      <AgentPage
        key={active}
        machine={machine}
        provider={active}
        handle={pages[active]}
        machineName={machineName}
        models={modelsOf(active)}
        pending={pending}
        antigravity={antigravity}
      />
    );
  else if (active === 'skills') body = <SkillsPage machine={machine} pages={pages} pending={pending} />;
  else if (active === 'machines')
    body = (
      <>
        <MachinesPage now={now} pending={pending} />
        <PeersPage machine={machine} now={now} pending={pending} />
      </>
    );
  else if (active === 'connections')
    body = <ConnectionsPage machine={machine} start={connect} item={item ?? null} />;
  else if (active === 'design') body = <DesignPage machine={machine} />;
  else if (active === 'extensions') body = <ExtensionsPage machine={machine} />;
  else if (active === 'plugins') body = <PluginsPage />;
  else if (active === 'beta') body = <BetaPage />;
  else if (active === 'developer') body = <DevSection machine={machine} />;
  else body = <AppsPage machine={machine} />;

  return (
    <SettingsShell
      section={active}
      pageOpen={section !== null}
      lead={lead}
      hidden={[
        ...(hasExtensions ? [] : (['extensions'] as const)),
        ...(phone ? (['developer'] as const) : []),
        ...(antigravity ? [] : (['antigravity'] as const)),
      ]}
      changed={changedSections}
      onPick={(next) => goTo({ kind: ROUTE.settings, section: next })}
      onBack={() =>
        goTo(
          active === 'connections' && item
            ? { kind: ROUTE.settings, section: 'connections' }
            : { kind: ROUTE.settings, section: null },
        )
      }
      onLeave={onOpenDrawer}
      island={<SettingsAgent machine={machine} changes={changes} />}
    >
      {body}
    </SettingsShell>
  );
};

export default SettingsScreen;
