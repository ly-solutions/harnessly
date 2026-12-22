// The Settings pages that are about the person and the fleet: «General», «Appearance», «Machines», «Apps».
import { useAppsFeed, useSignIn } from '@/next/bindings/settings-data';
import type { ISettingChangesHandle } from '@/next/bindings/settings-changes';
import type { Pending } from '@/next/bindings/settings-agents';
import AppearanceSection from '@/next/features/settings/appearance-section';
import InterfacePage from '@/next/features/settings/interface-page';
import { HostDetailPage, HostsListPage } from '@/next/features/settings/hosts-page';
import MorePage from '@/next/features/settings/more-page';
import VoiceLiveSettings from '@/next/features/voice-live/settings';
import PersonSync from '@/next/bindings/settings-person-sync';
import { PeersPage } from '@/next/bindings/settings-peers';
import { DesignPage } from '@/next/bindings/settings-design';
import { useMachineInstall } from '@/next/bindings/use-machine-install';
import { fetchEngine } from '@/next/features/designly/api';
import { patchBundleDesign } from '@/next/stores/settings-bundle';
import { PluginsPage } from '@/next/bindings/settings-plugins';
import { ChromeSandboxGroup } from '@/next/bindings/settings-browser';
import { ExtensionsPage } from '@/next/features/app-views/slot-pages';
import DevSection from '@/next/features/devmode/dev-section';
import NavMenuGroup, { type INavEntry } from '@/next/features/settings/nav-menu-group';
import { NAV_ITEM, appKey, navLayout, type TNavItem } from '@/next/features/sidebar/nav-layout';
import { useInstalledApps } from '@/next/features/app-views/api';
import { menuApps } from '@/next/features/app-main/chat-apps';
import AppsSection from '@/next/features/settings/apps-section';
import BetaSection from '@/next/features/settings/beta-section';
import GeneralSection from '@/next/features/settings/general-section';
import UpdateGroup from '@/next/features/settings/update-group';
import MachineMoveCard from '@/next/bindings/machine-move-card';
import ChecksGroup from '@/next/features/settings/checks-group';
import BaseSkipped from '@/next/features/settings/base-skipped';
import { askBaseSkip, loadBase, type IBaseItem } from '@/next/features/setup/api';
import {
  browserChecks,
  fixMachineCheck,
  loadMachineChecks,
  type IMachineCheck,
} from '@/next/features/settings/machine-checks';
import { applyMachineUpdate, loadUpdateInfo, type TUpdateInfo } from '@/next/features/update/machine-update';
import { machineRows } from '@/next/features/settings/machines';
import { ObjectActions } from '@/next/features/app-views/slot-pages';
import MachinesSection from '@/next/features/settings/machines-section';
import ThisComputerCard from '@/next/features/settings/this-computer-card';
import { loadRuntimeSettings, saveRuntimeSettings, signOut } from '@/next/features/settings/api';
import { useEffect, useState } from 'react';
import { locale, t } from '@/next/i18n';
import { useBuiltInApps } from '@/next/bindings/use-builtin-apps';
import BuiltInRows from '@/next/features/builtin-apps/builtin-rows';
import { Group } from '@/next/features/settings/rows';
import { pageText } from '@/next/bindings/outcome';
import {
  DEFAULT_DELEGATION,
  type DelegationSettings,
  type MachineId,
  type Provider,
  type RuntimeSettings,
} from '@/next/protocol/v2';
import { goTo, ROUTE } from '@/next/routes/routes';
import { bootNext, shutdownNext } from '@/next/boot';
import { appConfig, saveLanguage, type TLanguage } from '@/platform/config';
import { offeredLanguages } from '@/platform/languages';
import { hasFeature, useMachineLoad, useMachines } from '@/next/stores/machines';
import { hub } from '@/next/core/realtime/hub';
import { useDeadline } from '@/next/ui/use-deadline';
import {
  DEFAULT_SETTINGS,
  patchSettings,
  useMe,
  type PatchResult,
  type PersonSettings,
} from '@/next/stores/me';
import { toast } from '@/next/ui/toast';
import { setTopTabs, useTopTabs } from '@/next/stores/tabs';
import { setBeta, useBeta } from '@/next/stores/beta';
import { setPaneAuto, setPaneAutoKind, usePaneAutoState } from '@/next/stores/pane-auto';
import {
  addPaneSite,
  paneSitesChanged,
  removePaneSite,
  resetPaneSites,
  usePaneSites,
} from '@/next/stores/pane-sites';
import PaneSitesGroup from '@/next/features/settings/pane-sites-group';
import { setFeedKind, useFeedKinds } from '@/next/stores/feed-kinds';
import {
  patchBundleChecks,
  patchBundleRuntime,
  patchBundleUpdate,
  useSettingsBundle,
} from '@/next/stores/settings-bundle';
import { useTheme } from '@/platform/theme';

/** The words for a change of the person's settings that did not go through. */
const patchError = (res: Exclude<PatchResult, { r: 'accepted' }>): string =>
  res.r === 'refused' ? t(`next.refuse.${res.code}`) : t('next.failure.network');

/** The language is read while the texts are drawn, so a new one is taken by a reload, once the browser has kept it. */
const changeLanguage = (language: TLanguage): void => {
  if (language === locale()) return;
  if (saveLanguage(language)) window.location.reload();
  else toast(t('next.settings.failed'), { tone: 'error' });
};

/** A change of the person's settings: resolves when the server took it, rejects with the reason when it did not. */
export const savePerson = async (patch: Partial<PersonSettings>): Promise<void> => {
  const res = await patchSettings(patch);
  if (res.r !== 'accepted') throw new Error(patchError(res));
};

/** The runtime's own settings of the machine: null until it says, and on a runtime that has none of them. */
const useRuntimeSettings = (machine: MachineId, stamp: string) => {
  const supported = hasFeature(machine, 'terminal-stop');
  const bundle = useSettingsBundle(machine);
  // Kept with the machine it came from: another machine's value is not shown while this one's is read.
  const [read, setRead] = useState<{ machine: MachineId; value: RuntimeSettings } | null>(null);
  useEffect(() => {
    if (!supported) return;
    let live = true;
    void loadRuntimeSettings(machine).then((res) => {
      if (live && 'ok' in res) {
        patchBundleRuntime(machine, res.value);
        setRead({ machine, value: res.value });
      }
    });
    return () => {
      live = false;
    };
    // `stamp` moves when the journal says a runtime setting changed (an agent's change, one taken back).
  }, [machine, supported, stamp]);
  const value = supported
    ? read?.machine === machine
      ? read.value
      : (bundle?.runtimeSettings ?? null)
    : null;
  // Pessimistic: the row moves when the runtime has kept the new value. It is asked for the whole as it was read with
  // the one change; the settings it does not name are the runtime's to keep.
  const save = async (patch: Partial<RuntimeSettings>): Promise<void> => {
    if (!value) return;
    const res = await saveRuntimeSettings(machine, { ...value, ...patch });
    if (!('ok' in res)) throw new Error(pageText(res));
    patchBundleRuntime(machine, res.value);
    setRead({ machine, value: res.value });
  };
  return { value, save };
};

/** «Обновления»: null until the runtime says, and on a runtime with nothing to tell. */
const useUpdateInfo = (machine: MachineId) => {
  const bundle = useSettingsBundle(machine);
  const [read, setRead] = useState<{ machine: MachineId; value: TUpdateInfo } | null>(null);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    let live = true;
    void loadUpdateInfo(machine).then((value) => {
      if (live && value) {
        patchBundleUpdate(machine, value);
        setRead({ machine, value });
      }
    });
    return () => {
      live = false;
    };
  }, [machine]);
  const value = read?.machine === machine ? read.value : (bundle?.update ?? null);
  const apply = async () => {
    setBusy(true);
    const next = await applyMachineUpdate(machine);
    setBusy(false);
    if (!next) {
      toast(t('next.settings.update.noAnswer'), { tone: 'error' });
      return;
    }
    const before = value?.kind === 'hub' ? value.machine : null;
    const updated: TUpdateInfo = { kind: 'hub', machine: next };
    patchBundleUpdate(machine, updated);
    setRead({ machine, value: updated });
    // Programs were replaced: the runtime restarts by itself and the page comes back to it.
    if (before && before.checked && !before.upToDate && next.upToDate && !next.error)
      toast(t('next.settings.update.done'));
  };
  const copy = () => {
    if (value?.kind !== 'hub') return;
    void navigator.clipboard.writeText(value.machine.command).then(
      () => toast(t('next.settings.update.copied')),
      () => toast(t('next.shellData.noClipboard'), { tone: 'error' }),
    );
  };
  return { value, busy, apply, copy };
};

/** «Проверка машины»: the machine's checks and this browser's, read when the page opens; empty until they come. */
const useMachineChecks = (machine: MachineId) => {
  const bundle = useSettingsBundle(machine);
  const [read, setRead] = useState<{ machine: MachineId; value: readonly IMachineCheck[] } | null>(null);
  const [browser, setBrowser] = useState<IMachineCheck[]>([]);
  const [fixing, setFixing] = useState<string | null>(null);
  useEffect(() => {
    let live = true;
    void loadMachineChecks(machine).then((value) => {
      if (live && value) {
        patchBundleChecks(machine, value);
        setRead({ machine, value });
      }
    });
    void browserChecks().then((value) => {
      if (live) setBrowser(value);
    });
    return () => {
      live = false;
    };
  }, [machine]);
  const serverChecks = read?.machine === machine ? read.value : (bundle?.checks ?? []);
  const checks = [...serverChecks, ...browser];
  // Pessimistic: the row goes when the machine says the check passes now.
  const fix = async (id: string) => {
    setFixing(id);
    const next = await fixMachineCheck(machine, id);
    setFixing(null);
    if (!next) {
      toast(t('next.settings.checks.fixFailed'), { tone: 'error' });
      return;
    }
    patchBundleChecks(machine, next);
    setRead({ machine, value: next });
    if (next.find((c) => c.id === id)?.ok) toast(t('next.settings.checks.fixed'));
  };
  const copy = (command: string) => {
    void navigator.clipboard.writeText(command).then(
      () => toast(t('next.settings.checks.copied')),
      () => toast(t('next.shellData.noClipboard'), { tone: 'error' }),
    );
  };
  return { checks, fixing, fix, copy };
};

/** The base package's skipped tools, read when the page opens. */
const useBaseSkipped = (machine: MachineId) => {
  const [read, setRead] = useState<{ machine: MachineId; items: readonly IBaseItem[] } | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  useEffect(() => {
    let live = true;
    void loadBase(machine).then((res) => {
      if (live && 'ok' in res) setRead({ machine, items: res.value.items });
    });
    return () => {
      live = false;
    };
  }, [machine]);
  const back = async (id: string) => {
    setBusy(id);
    const res = await askBaseSkip(machine, id, false);
    setBusy(null);
    if (!('ok' in res)) {
      toast(t('next.settings.base.backFailed'), { tone: 'error' });
      return;
    }
    setRead({ machine, items: res.value.items });
    toast(t('next.settings.base.backed'));
  };
  return { items: read?.machine === machine ? read.items : [], busy, back };
};

/** «Оформление»: the theme and the palette are this browser's, the text size is the person's (pessimistic). */
/** The menu's items the settings page lists: what the sidebar of the new interface has, Sinopia Studio included. */
const NAV_ENTRIES: readonly { key: TNavItem; icon: string; label: () => string }[] = [
  { key: NAV_ITEM.newChat, icon: 'square-pen', label: () => t('next.sidebar.newChat') },
  { key: NAV_ITEM.search, icon: 'search', label: () => t('next.sidebar.search') },
  { key: NAV_ITEM.designly, icon: 'palette', label: () => t('next.sidebar.designly') },
  { key: NAV_ITEM.apps, icon: 'layout-grid', label: () => t('next.sidebar.apps') },
];

/** «Меню слева»: the sidebar's layout over the menu's items and the apps that can stand in it (features/sidebar/nav-layout). */
const NavMenuPage = ({ machine, pending }: { machine: MachineId; pending: Pending }) => {
  const me = useMe();
  const installed = useInstalledApps(machine).list;
  const { run, pending: waiting } = pending;
  if (me.k !== 'ready' || installed === null) return null;
  const nav = me.me.settings.nav;
  const entries: Record<string, INavEntry> = {};
  for (const item of NAV_ENTRIES) entries[item.key] = { label: item.label(), icon: item.icon };
  entries[appKey('review')] = { label: t('next.reviewApp.title'), icon: 'git-pull-request' };
  const apps = menuApps(installed.apps);
  for (const a of apps) entries[appKey(a.id)] = { label: a.name, icon: a.icon || 'layout-grid' };
  const layout = navLayout(
    nav,
    NAV_ENTRIES.map((e) => e.key),
    ['review', ...apps.map((a) => a.id)],
  );
  const save = (next: PersonSettings['nav']) =>
    run('nav', t('next.settings.failed'), () => savePerson({ nav: next }));
  return (
    <NavMenuGroup
      layout={layout}
      entries={entries}
      busy={waiting.has('nav')}
      onSave={save}
      onReset={() => void save(DEFAULT_SETTINGS.nav)}
    />
  );
};

export const AppearancePage = ({ machine, pending }: { machine: MachineId; pending: Pending }) => {
  const me = useMe();
  const { theme, resolvedTheme, setTheme, palette, setPalette } = useTheme();
  const settings = me.k === 'ready' ? me.me.settings : DEFAULT_SETTINGS;
  const { run, pending: waiting } = pending;
  return (
    <>
      <AppearanceSection
        theme={theme}
        mode={resolvedTheme}
        palette={palette}
        textSize={settings.textSize}
        textBusy={waiting.has('textSize')}
        onTheme={setTheme}
        onPalette={setPalette}
        onTextSize={(textSize) =>
          void run('textSize', t('next.settings.failed'), () => savePerson({ textSize }))
        }
      />
      <NavMenuPage machine={machine} pending={pending} />
    </>
  );
};

interface IGeneralPageProps {
  machine: MachineId;
  /** The name the sidebar shows for the person. */
  name: string;
  pending: Pending;
  /** The journal of the settings' changes: the rows an agent has just changed are lit. */
  changes: ISettingChangesHandle;
}

export const GeneralPage = ({ machine, name, pending, changes }: IGeneralPageProps) => {
  const me = useMe();
  const password = useSignIn(machine);
  const topTabs = useTopTabs();
  const paneAuto = usePaneAutoState();
  const paneSites = usePaneSites();
  const feedKinds = useFeedKinds();
  const runtime = useRuntimeSettings(machine, changes.stampOf('runtime.'));
  const update = useUpdateInfo(machine);
  const machineChecks = useMachineChecks(machine);
  const baseSkipped = useBaseSkipped(machine);
  const installer = useMachineInstall(machine);
  const installingIds = new Set([
    ...installer.installing,
    ...(machineChecks.fixing ? [machineChecks.fixing] : []),
  ]);
  const onInstallItem = (id: string, fallbackCommand?: string) => {
    if (!id.startsWith('install:')) {
      void machineChecks.fix(id);
      return;
    }
    void installer.install(id, { fallbackCommand });
  };
  const settings = me.k === 'ready' ? me.me.settings : DEFAULT_SETTINGS;
  const email = me.k === 'ready' ? me.me.email : null;
  const { run, pending: waiting } = pending;
  const failure = t('next.settings.failed');
  const hubUrl = appConfig().hubUrl;

  const hint = email ?? (password ? t('next.settings.general.byPassword') : null);
  return (
    <GeneralSection
      marks={changes.marks}
      enterSends={settings.enterSends}
      sendImmediately={settings.sendImmediately}
      onSendImmediately={(sendImmediately) =>
        void run('sendImmediately', failure, () => savePerson({ sendImmediately }))
      }
      dayStartHour={settings.dayStartHour}
      topTabs={topTabs}
      paneAuto={paneAuto.on}
      paneAutoKinds={paneAuto.kinds}
      links={
        <PaneSitesGroup
          sites={paneSites}
          changed={paneSitesChanged()}
          onAdd={(site) => void addPaneSite(site)}
          onRemove={removePaneSite}
          onReset={resetPaneSites}
        />
      }
      feedKinds={feedKinds}
      language={locale()}
      languages={offeredLanguages(appConfig().features.languages)}
      onLanguage={changeLanguage}
      account={{ name, hint, canSignOut: password || hubUrl !== null }}
      idleStop={runtime.value?.idleStop ?? null}
      limitContinue={runtime.value?.limitContinue ?? null}
      restartContinue={runtime.value?.restartContinue ?? null}
      delegation={runtime.value ? (runtime.value.delegation ?? DEFAULT_DELEGATION) : null}
      busy={new Set(waiting.keys())}
      onEnterSends={(enterSends) => void run('enterSends', failure, () => savePerson({ enterSends }))}
      onDayStartHour={(dayStartHour) => void run('dayStartHour', failure, () => savePerson({ dayStartHour }))}
      onTopTabs={setTopTabs}
      onPaneAuto={setPaneAuto}
      onPaneAutoKind={setPaneAutoKind}
      onFeedKind={setFeedKind}
      onIdleStop={(idleStop) => void run('idleStop', failure, () => runtime.save({ idleStop }))}
      onLimitContinue={(on) =>
        void run('limitContinue', failure, () => runtime.save({ limitContinue: on ? 'on' : 'off' }))
      }
      onRestartContinue={(on) =>
        void run('restartContinue', failure, () => runtime.save({ restartContinue: on ? 'on' : 'off' }))
      }
      onDelegation={(delegation: DelegationSettings) =>
        void run('delegation', failure, () => runtime.save({ delegation }))
      }
      updates={
        update.value ? (
          <UpdateGroup
            info={update.value}
            busy={update.busy}
            onUpdate={() => void update.apply()}
            onCopy={update.copy}
          />
        ) : null
      }
      checks={
        <>
          <ChecksGroup
            checks={machineChecks.checks}
            fixing={machineChecks.fixing}
            installingIds={installingIds}
            onCopy={machineChecks.copy}
            onFix={(id) => void machineChecks.fix(id)}
            onInstall={onInstallItem}
          />
          <BaseSkipped
            items={baseSkipped.items}
            busy={baseSkipped.busy}
            onBack={(id) => void baseSkipped.back(id)}
          />
        </>
      }
      onSignOut={() => {
        void signOut(machine).then((res) => {
          if ('ok' in res) {
            // Behind a hub the session is the hub's: signing out lands on its sign-in page.
            if (hubUrl) window.location.assign(`${hubUrl}/signin`);
            else window.location.reload();
          } else toast(t('next.settings.general.signOutFailed'), { tone: 'error' });
        });
      }}
    />
  );
};

interface IMachinesPageProps {
  now: number;
  pending: Pending;
}

export const MachinesPage = ({ now, pending }: IMachinesPageProps) => {
  const me = useMe();
  const machines = useMachines();
  const { run, pending: waiting } = pending;
  const defaultMachine = me.k === 'ready' ? me.me.settings.defaultMachine : null;
  const rows = machines === null ? null : machineRows(machines, defaultMachine, now);
  // The fleet comes with the start; a start that does not finish says so with a retry instead of «Загрузка» for ever.
  const wait = useDeadline(rows === null);
  const failed = wait.expired
    ? {
        reason: t('next.load.noAnswer'),
        onRetry: () => shutdownNext().then(() => bootNext()),
      }
    : null;
  return (
    <>
      <MachinesSection
        rows={rows}
        failed={failed}
        busy={new Set(waiting.keys())}
        onMakeMain={(id) => void run(id, t('next.settings.failed'), () => savePerson({ defaultMachine: id }))}
        below={(row) => <MachineMoveCard machine={row.id} name={row.name} online={row.online} />}
      />
      <ThisComputerCard
        machines={(rows ?? []).filter((row) => row.online).map((row) => ({ id: row.id, name: row.name }))}
      />
      {(rows ?? []).map((row) => (
        <ObjectActions
          key={row.id}
          machine={row.id}
          object={{ kind: 'machine', id: row.id, name: row.name }}
        />
      ))}
    </>
  );
};

export const AppsPage = ({ machine }: { machine: MachineId }) => {
  const feed = useAppsFeed(machine, true);
  let error: string | null = null;
  if (!hasFeature(machine, 'apps-hub')) error = t('next.apps.unsupported');
  else if (feed.state.k === 'failed') error = feed.state.text;
  const builtIn = useBuiltInApps(machine);
  return (
    <>
      {builtIn.apps.length > 0 && (
        <Group title={t('next.apps.builtin.title')}>
          <BuiltInRows apps={builtIn.apps} onSwitch={builtIn.onSwitch} />
        </Group>
      )}
      <AppsSection
        feed={feed.state.k === 'ready' ? feed.state.value : null}
        error={error}
        onOpen={() => goTo({ kind: ROUTE.tasks })}
        onRetry={feed.retry}
        onConnections={() => goTo({ kind: ROUTE.settings, section: 'connections' })}
      />
    </>
  );
};

export const BetaPage = () => <BetaSection flags={useBeta()} onChange={setBeta} />;

/** Redesigned «Интерфейс» page: merges Appearance, Window & chat, Work, Links, Feed, Left menu, Voice. */
export const InterfaceSettingsPage = ({
  machine,
  pending,
  onOpenSub,
  onOpenChatGpt,
}: {
  machine: MachineId;
  pending: Pending;
  onOpenSub: (sub: 'themes' | 'voice' | 'takes' | 'keys') => void;
  onOpenChatGpt?: () => void;
}) => {
  const me = useMe();
  const { theme, setTheme, palette, setPalette } = useTheme();
  const topTabs = useTopTabs();
  const paneAuto = usePaneAutoState();
  const paneSites = usePaneSites();
  const feedKinds = useFeedKinds();
  const settings = me.k === 'ready' ? me.me.settings : DEFAULT_SETTINGS;
  const { run, pending: waiting } = pending;
  const failure = t('next.settings.failed');

  return (
    <InterfacePage
      theme={theme}
      palette={palette}
      textSize={settings.textSize}
      textBusy={waiting.has('textSize')}
      topTabs={topTabs}
      paneAuto={paneAuto.on}
      paneAutoKinds={paneAuto.kinds}
      language={locale()}
      languages={offeredLanguages(appConfig().features.languages)}
      enterSends={settings.enterSends}
      sendImmediately={settings.sendImmediately}
      onSendImmediately={(sendImmediately) =>
        void run('sendImmediately', failure, () => savePerson({ sendImmediately }))
      }
      busy={new Set(waiting.keys())}
      feedKinds={feedKinds}
      links={
        <PaneSitesGroup
          sites={paneSites}
          changed={paneSitesChanged()}
          onAdd={(site) => void addPaneSite(site)}
          onRemove={removePaneSite}
          onReset={resetPaneSites}
        />
      }
      navMenu={<NavMenuPage machine={machine} pending={pending} />}
      voiceLive={<VoiceLiveSettings machine={machine} />}
      onTheme={setTheme}
      onPalette={setPalette}
      onTextSize={(textSize) => void run('textSize', failure, () => savePerson({ textSize }))}
      onTopTabs={setTopTabs}
      onPaneAuto={setPaneAuto}
      onPaneAutoKind={setPaneAutoKind}
      onLanguage={changeLanguage}
      onEnterSends={(enterSends) => void run('enterSends', failure, () => savePerson({ enterSends }))}
      onFeedKind={setFeedKind}
      onOpenSub={onOpenSub}
      onOpenChatGpt={onOpenChatGpt}
    />
  );
};

const HostDetailBinding = ({
  targetMachine,
  row,
  agents,
  busyMain,
  onBack,
  onMakeMain,
  onOpenAgent,
}: {
  targetMachine: MachineId;
  row: ReturnType<typeof machineRows>[number];
  agents: readonly import('@/next/protocol/v2').MachineAgent[];
  busyMain: boolean;
  onBack: () => void;
  onMakeMain: () => void;
  onOpenAgent: (provider: Provider) => void;
}) => {
  const bundle = useSettingsBundle(targetMachine);
  const load = useMachineLoad(targetMachine) ?? null;
  useEffect(() => hub.watchLoad(targetMachine), [targetMachine]);
  const machineChecks = useMachineChecks(targetMachine);
  const baseSkipped = useBaseSkipped(targetMachine);
  const installer = useMachineInstall(targetMachine);
  const fixAll = async () => {
    const fixable = machineChecks.checks.filter((c) => !c.ok && c.fixable);
    for (const c of fixable) await machineChecks.fix(c.id);
  };
  const onInstallItem = (id: string, fallbackCommand?: string) => {
    if (!id.startsWith('install:')) {
      void machineChecks.fix(id);
      return;
    }
    void installer.install(id, {
      fallbackCommand,
      onDone: () => {
        void fetchEngine(targetMachine)
          .then((eng) => patchBundleDesign(targetMachine, eng))
          .catch(() => undefined);
      },
    });
  };
  const installingIds = new Set([
    ...installer.installing,
    ...(machineChecks.fixing ? [machineChecks.fixing] : []),
  ]);
  const designEngine = bundle?.designEngine ?? null;
  return (
    <HostDetailPage
      row={row}
      agents={agents}
      load={load}
      designEngine={designEngine}
      checks={machineChecks.checks}
      busyMain={busyMain}
      onBack={onBack}
      onMakeMain={onMakeMain}
      onFixAll={() => void fixAll()}
      onOpenAgent={onOpenAgent}
      installingIds={installingIds}
      onInstallItem={onInstallItem}
      onCopyCommand={machineChecks.copy}
      checksView={
        <>
          <ChecksGroup
            checks={machineChecks.checks}
            fixing={machineChecks.fixing}
            installingIds={installingIds}
            onCopy={machineChecks.copy}
            onFix={(id) => void machineChecks.fix(id)}
            onInstall={onInstallItem}
          />
          <BaseSkipped
            items={baseSkipped.items}
            busy={baseSkipped.busy}
            onBack={(id) => void baseSkipped.back(id)}
          />
        </>
      }
      moveCard={<MachineMoveCard machine={row.id} name={row.name} online={row.online} />}
      toolsView={
        designEngine && designEngine.source !== 'file' && designEngine.fetch ? (
          <DesignPage machine={targetMachine} />
        ) : null
      }
    />
  );
};

/** Redesigned «Виртуальные машины» page & per-machine detail page. */
export const HostsSettingsPage = ({
  hubUrl,
  machine,
  item,
  now,
  pending,
  changes,
  onOpenHost,
  onBack,
  onOpenAgent,
}: {
  machine: MachineId;
  item?: string;
  now: number;
  pending: Pending;
  changes: ISettingChangesHandle;
  hubUrl: string | null;
  onOpenHost: (id: string) => void;
  onBack: () => void;
  onOpenAgent: (provider: Provider) => void;
}) => {
  const me = useMe();
  const machines = useMachines();
  const runtime = useRuntimeSettings(machine, changes.stampOf('runtime.'));
  const { run, pending: waiting } = pending;
  const failure = t('next.settings.failed');
  const defaultMachine = me.k === 'ready' ? me.me.settings.defaultMachine : null;
  const rows = machines === null ? null : machineRows(machines, defaultMachine, now);
  const wait = useDeadline(rows === null);
  const failed = wait.expired
    ? {
        reason: t('next.load.noAnswer'),
        onRetry: () => shutdownNext().then(() => bootNext()),
      }
    : null;

  if (item && item !== 'add') {
    const row = rows?.find((r) => r.id === item) ?? null;
    const view = machines?.find((m) => m.machine.id === item) ?? null;
    if (row) {
      return (
        <HostDetailBinding
          key={row.id}
          targetMachine={row.id}
          row={row}
          agents={view?.machine.agents ?? []}
          busyMain={waiting.has(row.id)}
          onBack={onBack}
          onMakeMain={() => void run(row.id, failure, () => savePerson({ defaultMachine: row.id }))}
          onOpenAgent={onOpenAgent}
        />
      );
    }
  }

  return (
    <HostsListPage
      rows={rows}
      failed={failed}
      busy={new Set(waiting.keys())}
      hubUrl={hubUrl}
      addOpenDefault={item === 'add'}
      thisComputer={
        <>
          <ThisComputerCard
            machines={(rows ?? []).filter((row) => row.online).map((row) => ({ id: row.id, name: row.name }))}
          />
          <PersonSync
            machine={machine}
            name={machines?.find((m) => m.machine.id === machine)?.machine.name ?? ''}
          />
        </>
      }
      peers={<PeersPage machine={machine} now={now} pending={pending} />}
      below={(row) => <MachineMoveCard machine={row.id} name={row.name} online={row.online} />}
      objectActions={
        <>
          {(rows ?? []).map((row) => (
            <ObjectActions
              key={row.id}
              machine={row.id}
              object={{ kind: 'machine', id: row.id, name: row.name }}
            />
          ))}
        </>
      }
      marks={changes.marks}
      idleStop={runtime.value?.idleStop ?? null}
      limitContinue={runtime.value?.limitContinue ?? null}
      restartContinue={runtime.value?.restartContinue ?? null}
      delegation={runtime.value ? (runtime.value.delegation ?? DEFAULT_DELEGATION) : null}
      onOpenHost={onOpenHost}
      onMakeMain={(id) => void run(id, failure, () => savePerson({ defaultMachine: id }))}
      onIdleStop={(idleStop) => void run('idleStop', failure, () => runtime.save({ idleStop }))}
      onLimitContinue={(on) =>
        void run('limitContinue', failure, () => runtime.save({ limitContinue: on ? 'on' : 'off' }))
      }
      onRestartContinue={(on) =>
        void run('restartContinue', failure, () => runtime.save({ restartContinue: on ? 'on' : 'off' }))
      }
      autoTitles={runtime.value?.autoTitles ?? null}
      nextPrompt={runtime.value?.nextPrompt ?? null}
      onAutoTitles={(on) =>
        void run('autoTitles', failure, () => runtime.save({ autoTitles: on ? 'on' : 'off' }))
      }
      onNextPrompt={(nextPrompt) => void run('nextPrompt', failure, () => runtime.save({ nextPrompt }))}
      onDelegation={(delegation: DelegationSettings) =>
        void run('delegation', failure, () => runtime.save({ delegation }))
      }
    />
  );
};

/** Redesigned «Дополнительно» page: Beta, Code review, Extensions, Updates, Dev mode, Sandbox, Help, Account. */
export const MoreSettingsPage = ({
  machine,
  name,
  phone,
  hasExtensions,
}: {
  machine: MachineId;
  name: string;
  phone: boolean;
  hasExtensions: boolean;
}) => {
  const me = useMe();
  const password = useSignIn(machine);
  const update = useUpdateInfo(machine);
  const email = me.k === 'ready' ? me.me.email : null;
  const hubUrl = appConfig().hubUrl;
  const hint = email ?? (password ? t('next.settings.general.byPassword') : null);

  return (
    <MorePage
      beta={<BetaPage />}
      plugins={<PluginsPage />}
      extensions={hasExtensions ? <ExtensionsPage machine={machine} /> : null}
      updates={
        update.value ? (
          <UpdateGroup
            info={update.value}
            busy={update.busy}
            onUpdate={() => void update.apply()}
            onCopy={update.copy}
          />
        ) : null
      }
      developer={!phone ? <DevSection machine={machine} /> : null}
      chromeSandbox={<ChromeSandboxGroup machine={machine} />}
      account={{ name, hint, canSignOut: password || hubUrl !== null }}
      onSignOut={() => {
        void signOut(machine).then((res) => {
          if ('ok' in res) {
            if (hubUrl) window.location.assign(`${hubUrl}/signin`);
            else window.location.reload();
          } else toast(t('next.settings.general.signOutFailed'), { tone: 'error' });
        });
      }}
    />
  );
};
