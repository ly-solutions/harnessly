// The redesigned 7-section Settings on mock data (?dev=settings&section=models|look|hosts|voice|more&theme=dark|light).
import '@/next/styles/tokens.css';
import '@/next/styles/base.css';
import '@/next/styles/shell.css';
import '@/next/styles/ui.css';
import '@/next/styles/icons.css';
import '@/next/styles/settings.css';
import '@/next/styles/settings-changes.css';
import '@/next/styles/settings-redesign.css';
import '@/next/styles/agent-page.css';
import '@/next/styles/providers.css';

import { useEffect, useState } from 'react';
import SettingsShell, { type ISettingsNavChild } from '@/next/features/settings/settings-shell';
import ModelsHubSection from '@/next/features/settings/models-hub-section';
import { AntigravityAccount } from '@/next/features/settings/antigravity-account';
import AgentSection from '@/next/features/settings/agent-section';
import GptSwitch from '@/next/features/providers/gpt-switch';
import InterfacePage, { ThemesSubPage } from '@/next/features/settings/interface-page';
import { HostDetailPage, HostsListPage } from '@/next/features/settings/hosts-page';
import MorePage from '@/next/features/settings/more-page';
import VoiceSection from '@/next/features/settings/voice-section';
import AccountScreen from '@/next/features/connections/account-screen';
import type { ConnectionAccount } from '@/next/features/connections/account-inventory';
import { Group, LinkRow, SwitchRow } from '@/next/features/settings/rows';
import {
  DEFAULT_LIMIT_RESET,
  withVoiceEngine,
  type LimitResetSettings,
  type VoiceSettings,
} from '@/next/stores/me';
import { DEFAULT_VOICE_PREFS } from '@/next/stores/voice';
import { DEFAULT_FEED_KINDS } from '@/next/stores/feed-kinds';
import type { TPalette } from '@/platform/theme';
import { pinLocale } from '@/next/i18n';
import type { SettingsSection } from '@/next/routes/routes';
import type { IMachineRow } from '@/next/features/settings/machines';
import type { MachineAgent, MachineId } from '@/next/protocol/v2';

const params = new URLSearchParams(window.location.search);
const INIT_SEC = (params.get('section') as SettingsSection) || 'models';
const INIT_ITEM = params.get('item') || undefined;
/** ?login=none|free|plus: the machine's sign-in to ChatGPT in «Голосовой ввод». */
const INIT_LOGIN = params.get('login');
const INIT_THEME = params.get('theme') === 'light' ? 'light' : 'dark';
pinLocale(params.get('lang') === 'en' ? 'en' : 'ru');

const MOCK_MACHINES: IMachineRow[] = [
  {
    id: 'dev-1' as MachineId,
    name: 'dev-1',
    host: 'dev-1.example.com',
    online: true,
    main: true,
    canMain: false,
    state: 'В сети',
    agents: 'Claude Code · Codex',
  },
  {
    id: 'mbp-local' as MachineId,
    name: 'MacBook Pro',
    host: 'workstation.local',
    online: false,
    main: false,
    canMain: true,
    state: 'Не в сети · 2 ч назад',
    agents: 'Claude Code',
  },
];

const MOCK_AGENTS: MachineAgent[] = [
  {
    provider: 'claude',
    status: 'ready',
    version: '2.1.0',
    canSwitchModel: true,
    models: [
      {
        id: 'opus',
        label: 'Opus 4.7',
        hint: '',
        efforts: ['low', 'medium', 'high', 'max'],
        defaultEffort: 'high',
      },
      {
        id: 'sonnet',
        label: 'Sonnet 4.6',
        hint: '',
        efforts: ['low', 'medium', 'high'],
        defaultEffort: 'medium',
      },
    ],
  },
  {
    provider: 'codex',
    status: 'ready',
    version: '1.4.0',
    canSwitchModel: true,
    models: [
      {
        id: 'gpt-5',
        label: 'GPT-5.4',
        hint: '',
        efforts: ['low', 'medium', 'high'],
        defaultEffort: 'medium',
      },
    ],
  },
];

const Gallery = () => {
  const [section, setSection] = useState<SettingsSection>(INIT_SEC);
  const [item, setItem] = useState<string | undefined>(INIT_ITEM);
  const [dayStartHour, setDayStartHour] = useState(3);
  const [limitReset, setLimitReset] = useState<LimitResetSettings>(DEFAULT_LIMIT_RESET);
  const [theme, setTheme] = useState<'light' | 'dark' | 'system'>(INIT_THEME);
  const [palette, setPalette] = useState<TPalette>('graphite');
  const [textSize, setTextSize] = useState<'s' | 'm' | 'l'>('m');
  const [topTabs, setTopTabs] = useState(true);
  const [paneAuto, setPaneAuto] = useState(true);
  const [enterSends, setEnterSends] = useState(true);
  // An account that had picked the ChatGPT plan before words while speaking: picking another model and back asks anew.
  const [voice, setVoice] = useState<VoiceSettings>({ engine: 'chatgpt', words: [] });

  useEffect(() => {
    document.documentElement.dataset.theme = theme === 'light' ? 'light' : 'dark';
    document.body.style.background = 'var(--hx-bg-app)';
  }, [theme]);

  const modelKids: ISettingsNavChild[] = [
    { id: 'claude', label: 'Claude Code', section: 'claude', agent: 'claude' },
    { id: 'codex', label: 'Codex', section: 'codex', agent: 'codex' },
    { id: 'antigravity', label: 'Antigravity', section: 'antigravity', agent: 'antigravity' },
    { id: 'chatgpt', label: 'ChatGPT', section: 'models', item: 'chatgpt', agent: 'codex' },
    { id: 'ext-kimi', label: 'Kimi Code', section: 'models', item: 'ext-kimi-1', agent: 'kimi' },
    { id: 'ext-qwen', label: 'Qwen Cloud', section: 'models', item: 'ext-qwen-1', agent: 'qwen' },
    { id: 'add-model', label: 'Добавить модель', section: 'models', item: 'add', icon: 'plus', isAdd: true },
    { id: 'smart', label: 'Фоновые задачи', section: 'smart', icon: 'zap', dividerBefore: true },
  ];
  const hostKids: ISettingsNavChild[] = [
    ...MOCK_MACHINES.map((m) => ({
      id: `host-${m.id}`,
      label: m.name,
      section: 'hosts' as const,
      item: m.id,
      icon: 'server',
    })),
    { id: 'add-host', label: 'Добавить машину', section: 'hosts', item: 'add', icon: 'plus', isAdd: true },
  ];

  let body = null;
  if (section === 'models') {
    body = (
      <ModelsHubSection
        connected={[
          {
            id: 'claude',
            label: 'Claude Code',
            summary: '2 модели · Max 20x',
            tone: 'ok',
            status: 'В сети',
            agent: 'claude',
            onOpen: () => setSection('claude'),
          },
          {
            id: 'codex',
            label: 'Codex',
            summary: '1 модель · Plus',
            tone: 'ok',
            status: 'В сети',
            agent: 'codex',
            onOpen: () => setSection('codex'),
          },
          {
            id: 'antigravity',
            label: 'Antigravity',
            summary: 'Подключить',
            tone: 'off',
            status: 'Не установлен',
            agent: 'antigravity',
            onInstall: () => {},
            onOpen: () => setSection('antigravity'),
          },
        ]}
        tiles={[
          {
            id: 'claude',
            label: 'Claude Code',
            category: 'providers',
            agent: 'claude',
            connected: true,
            onOpen: () => setSection('claude'),
          },
          {
            id: 'codex',
            label: 'Codex',
            category: 'providers',
            agent: 'codex',
            connected: true,
            onOpen: () => setSection('codex'),
          },
          { id: 'chatgpt', label: 'ChatGPT', category: 'providers', agent: 'codex', onOpen: () => {} },
          {
            id: 'antigravity',
            label: 'Antigravity',
            category: 'providers',
            agent: 'antigravity',
            connected: false,
            onOpen: () => setSection('antigravity'),
          },
          {
            id: 'kimi',
            label: 'Kimi',
            category: 'providers',
            agent: 'kimi',
            connected: true,
            onOpen: () => {},
          },
          { id: 'glm', label: 'Z.AI GLM', category: 'providers', agent: 'glm', onOpen: () => {} },
          { id: 'grok', label: 'Grok', category: 'providers', agent: 'grok', onOpen: () => {} },
          { id: 'deepseek', label: 'DeepSeek', category: 'providers', agent: 'deepseek', onOpen: () => {} },
          {
            id: 'qwen',
            label: 'Qwen Cloud',
            category: 'providers',
            agent: 'qwen',
            connected: true,
            onOpen: () => {},
          },
          {
            id: 'openrouter',
            label: 'OpenRouter',
            category: 'providers',
            agent: 'openrouter',
            onOpen: () => {},
          },
          { id: 'mistral', label: 'Mistral', category: 'providers', agent: 'mistral', onOpen: () => {} },
          { id: 'speech', label: 'Голос и медиа', category: 'media', icon: 'mic', onOpen: () => {} },
          { id: 'local', label: 'Своя модель', category: 'own', agent: 'ollama', onOpen: () => {} },
          { id: 'custom', label: 'Свой адрес', category: 'own', icon: 'server', onOpen: () => {} },
        ]}
        dayStartHour={dayStartHour}
        limitReset={limitReset}
        bgFeatures={[
          {
            id: 'summaries',
            title: 'Сводки и подсказки',
            description: 'Короткий итог ответа и подсказки следующих шагов',
            assigned: 'Kimi Code · kimi-k2',
          },
          {
            id: 'settings-agent',
            title: 'Помощник настроек',
            description: 'Быстрые правки в строке внизу экрана',
            assigned: 'Claude · Haiku 4.5',
          },
          {
            id: 'search',
            title: 'Поиск по истории',
            description: 'Семантический поиск по чатам',
            assigned: 'Как сейчас',
          },
          {
            id: 'triage',
            title: 'Разбор входящих',
            description: 'Сортировка писем и сообщений',
            assigned: 'Как сейчас',
          },
        ]}
        onDayStartHour={setDayStartHour}
        onLimitReset={setLimitReset}
        onOpenSmart={() => setSection('smart')}
      />
    );
  } else if (section === 'claude' || section === 'codex') {
    const isCodex = section === 'codex';
    const agentModels = MOCK_AGENTS.find((a) => a.provider === section)?.models ?? [];
    body = (
      <AgentSection
        settings={{
          provider: section,
          path: isCodex ? '~/.codex/config.toml' : '~/.claude/settings.json',
          rev: 'mock',
          options: isCodex
            ? [
                { key: 'model', value: 'gpt-5' },
                { key: 'effort', value: 'high' },
                { key: 'approval', value: 'never' },
              ]
            : [
                { key: 'model', value: 'opus' },
                { key: 'effort', value: 'high' },
                { key: 'permissionMode', value: 'default' },
                { key: 'memory', value: true },
              ],
          account: {
            signedIn: true,
            method: 'subscription',
            plan: isCodex ? 'Plus' : 'Max',
            who: 'alexey@example.com',
          },
          rules: null,
          env: [],
          mcp: [],
        }}
        models={agentModels}
        busy={new Set()}
        onOption={() => {}}
        primaryExtra={
          isCodex ? (
            <div className="hx-apage__row">
              <GptSwitch
                quiet
                icon="arrow-left-right"
                preset={{
                  id: 'gpt',
                  label: 'GPT',
                  vendor: 'gpt',
                  via: 'codex',
                  host: 'api.openai.com',
                  hint: '',
                  key: { configured: true, tail: null },
                  models: agentModels,
                  switch: { on: true },
                }}
                ready
                onSwitch={async () => null}
              />
            </div>
          ) : undefined
        }
      />
    );
  } else if (section === 'look') {
    body = (
      <InterfacePage
        theme={theme}
        palette={palette}
        textSize={textSize}
        textBusy={false}
        topTabs={topTabs}
        paneAuto={paneAuto}
        paneAutoKinds={{ files: true, design: true, artifacts: true, browser: true }}
        language="ru"
        languages={['ru', 'en']}
        enterSends={enterSends}
        busy={new Set()}
        feedKinds={DEFAULT_FEED_KINDS}
        links={null}
        navMenu={null}
        voiceLive={null}
        onTheme={(v) => setTheme(v)}
        onPalette={(v) => setPalette(v)}
        onTextSize={setTextSize}
        onTopTabs={setTopTabs}
        onPaneAuto={setPaneAuto}
        onPaneAutoKind={() => {}}
        onLanguage={() => {}}
        onEnterSends={setEnterSends}
        onFeedKind={() => {}}
        onOpenSub={(sub) => setSection(sub)}
        onOpenChatGpt={() => {
          setSection('models');
          setItem('chatgpt');
        }}
      />
    );
  } else if (section === 'themes') {
    body = <ThemesSubPage onBack={() => setSection('look')} />;
  } else if (section === 'hosts' && item && item !== 'add') {
    const row = MOCK_MACHINES.find((m) => m.id === item) ?? MOCK_MACHINES[0];
    body = (
      <HostDetailPage
        row={row}
        agents={[
          ...MOCK_AGENTS,
          {
            provider: 'antigravity',
            status: 'missing',
            version: null,
            canSwitchModel: false,
            models: [],
          },
        ]}
        load={{
          at: 1733200000000,
          cpu: 0.34,
          memUsed: 11.4 * 1024 ** 3,
          memTotal: 32 * 1024 ** 3,
          diskFree: 148 * 1024 ** 3,
          diskTotal: 256 * 1024 ** 3,
          busyAgents: 2,
        }}
        designEngine={{
          source: 'own',
          release: null,
          chrome: true,
          ffmpeg: false,
          fetch: '',
        }}
        checks={[
          { id: 'tmux', ok: true, title: 'tmux', detail: '3.4', fixCommand: '', fixable: false },
          { id: 'git', ok: true, title: 'Git', detail: '2.45.2', fixCommand: '', fixable: false },
          { id: 'cli', ok: true, title: 'Агенты CLI', detail: 'Установлен', fixCommand: '', fixable: false },
          {
            id: 'claude-ver',
            ok: true,
            title: 'Claude Code 2.1.335',
            detail: 'последняя версия · /usr/local/bin/claude',
            fixCommand: '',
            fixable: false,
          },
          {
            id: 'codex-ver',
            ok: true,
            title: 'Codex 0.173.0',
            detail: 'последняя версия · /usr/local/bin/codex',
            fixCommand: '',
            fixable: false,
          },
          {
            id: 'git-sign',
            ok: true,
            title: 'Git-подпись',
            detail: 'Установлен',
            fixCommand: '',
            fixable: false,
          },
          {
            id: 'path',
            ok: true,
            title: 'PATH ~/.local/bin',
            detail: 'Установлен',
            fixCommand: '',
            fixable: false,
          },
          {
            id: 'apps_boundary_kernel',
            ok: false,
            title: 'Изоляция',
            detail: 'kernel Landlock v4, нужно 6',
            fixCommand: '',
            fixable: false,
          },
          {
            id: 'agent-browser',
            ok: true,
            title: 'Agent browser',
            detail: '/usr/bin/google-chrome; Chrome/157; headless; sandbox enabled',
            fixCommand: '',
            fixable: false,
          },
          { id: 'disk', ok: true, title: 'Диск', detail: 'Установлен', fixCommand: '', fixable: false },
        ]}
        checksView={null}
        toolsView={null}
        moveCard={null}
        busyMain={false}
        onBack={() => setItem(undefined)}
        onMakeMain={() => {}}
        onFixAll={() => {}}
        onOpenAgent={(p) => {
          setSection(p);
          setItem(undefined);
        }}
        onInstallItem={() => {}}
        onCopyCommand={() => {}}
      />
    );
  } else if (section === 'hosts') {
    body = (
      <HostsListPage
        rows={MOCK_MACHINES}
        busy={new Set()}
        hubUrl="https://hub.example.com"
        addOpenDefault={item === 'add'}
        thisComputer={<div className="hx-set__row-hint">Подключение этого компьютера</div>}
        peers={null}
        marks={{}}
        idleStop="2h"
        limitContinue="on"
        restartContinue="on"
        autoTitles="on"
        nextPrompt="everywhere"
        delegation={{ maxChildren: 4, anyChat: true, delivery: 'step' }}
        onOpenHost={(id) => setItem(id)}
        onMakeMain={() => {}}
        onIdleStop={() => {}}
        onLimitContinue={() => {}}
        onRestartContinue={() => {}}
        onAutoTitles={() => {}}
        onNextPrompt={() => {}}
        onDelegation={() => {}}
      />
    );
  } else if (section === 'connections') {
    const mockAccounts: ConnectionAccount[] = [
      {
        source: 'native',
        id: 'yt',
        provider: 'youtrack',
        name: 'tracker.example.com',
        identity: 'alexey',
        host: 'tracker.example.com',
        state: 'ready',
        route: 'runtime',
        holder: '',
        primary: true,
        capabilities: ['issues'],
        grants: { kind: 'unknown' },
      },
      {
        source: 'native',
        id: 'gl',
        provider: 'gitlab',
        name: 'gitlab.example.com',
        identity: 'alexey',
        host: 'gitlab.example.com',
        state: 'ready',
        route: 'runtime',
        holder: '',
        capabilities: ['mr', 'ci'],
        grants: { kind: 'unknown' },
      },
      {
        source: 'mcp',
        id: 'docs',
        provider: 'docs',
        name: 'docs',
        identity: '',
        host: '127.0.0.1:17382',
        state: 'unreachable',
        route: 'runtime',
        holder: '',
        capabilities: [],
        grants: { kind: 'unknown' },
      },
      {
        source: 'mcp',
        id: 'crm',
        provider: 'crm',
        name: 'crm',
        identity: '',
        host: '127.0.0.1:17382',
        state: 'ready',
        route: 'runtime',
        holder: '',
        capabilities: [],
        grants: { kind: 'unknown' },
      },
      {
        source: 'mcp',
        id: 'grafana',
        provider: 'grafana',
        name: 'grafana',
        identity: '',
        host: '127.0.0.1:17382',
        state: 'ready',
        route: 'runtime',
        holder: '',
        capabilities: [],
        grants: { kind: 'unknown' },
      },
      {
        source: 'mcp',
        id: 'posthog',
        provider: 'posthog',
        name: 'posthog',
        identity: '',
        host: '127.0.0.1:17382',
        state: 'signin',
        route: 'runtime',
        holder: '',
        capabilities: [],
        grants: { kind: 'unknown' },
      },
      {
        source: 'mcp',
        id: 'radar',
        provider: 'k8s',
        name: 'radar-eu',
        identity: '',
        host: '127.0.0.1:17382',
        state: 'ready',
        route: 'runtime',
        holder: '',
        capabilities: [],
        grants: { kind: 'unknown' },
      },
    ];
    body = (
      <AccountScreen
        accounts={mockAccounts}
        pending={false}
        problems={[]}
        hasStart={false}
        serviceOpen={false}
        onConnect={() => {}}
        catalog={null}
        waiting={null}
        manage={() => null}
      />
    );
  } else if (section === 'voice') {
    body = (
      <VoiceSection
        engine={null}
        prefs={DEFAULT_VOICE_PREFS}
        microphones={null}
        modelBusy={false}
        engineBusy={false}
        voice={voice}
        speechKeys={{
          openai: { configured: true, tail: '….abcd' },
          yandex: { configured: false, tail: null },
          'yandex-folder': { configured: false, tail: null },
          ...(INIT_LOGIN === 'none'
            ? { chatgpt: false, chatgptAccount: null }
            : { chatgpt: true, chatgptAccount: { email: 'person@example.org', plan: INIT_LOGIN ?? 'plus' } }),
        }}
        voiceBusy={false}
        onVoiceEngine={(next) => setVoice(withVoiceEngine(voice, next))}
        onChatGPTLogin={() => {}}
        onLive={(live) => setVoice({ ...voice, live })}
        onWords={async (words) => {
          setVoice({ ...voice, words });
          return null;
        }}
        onDevice={() => {}}
        onLang={() => {}}
        onModel={() => {}}
        onBuiltin={() => {}}
        onRemote={async () => null}
        onCopyInstall={() => {}}
      />
    );
  } else if (section === 'antigravity') {
    body = (
      <AntigravityAccount
        agent={{
          provider: 'antigravity',
          status: 'missing',
          version: null,
          canSwitchModel: false,
          models: [],
        }}
        onInstall={() => {}}
      />
    );
  } else {
    body = (
      <MorePage
        beta={
          <Group title="Бета">
            <SwitchRow
              label="Новые возможности"
              hint="Ранний доступ к экспериментам"
              on={false}
              onChange={() => {}}
            />
          </Group>
        }
        plugins={null}
        extensions={null}
        updates={
          <Group title="Обновления">
            <LinkRow label="Актуальная версия 0.319.0" action="Проверить" onAction={() => {}} />
          </Group>
        }
        developer={null}
        chromeSandbox={null}
        account={{ name: 'Alexey Petrov', hint: 'alexey@example.com', canSignOut: true }}
        onSignOut={() => {}}
      />
    );
  }

  return (
    <div className="hx-root" style={{ position: 'fixed', inset: 0, background: 'var(--hx-bg-app)' }}>
      <SettingsShell
        section={section}
        item={item}
        pageOpen
        hideTitle={section === 'hosts' && Boolean(item) && item !== 'add'}
        modelKids={modelKids}
        hostKids={hostKids}
        hubUrl="https://hub.example.com"
        onPick={(s, it) => {
          setSection(s);
          setItem(it);
        }}
        onBack={() => setItem(undefined)}
        onLeave={() => {}}
      >
        {body}
      </SettingsShell>
    </div>
  );
};

export default Gallery;
