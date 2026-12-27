// Redesigned «Виртуальные машины» page and per-machine detail page (Sinopia board #139):
// Machine list with click-through to each machine's health & environment page, inline «+ Add machine» panel
// (This computer / Own server / Cloud), and «For all machines» (peers, machine work, folders, delegation).
import { useState, type ReactNode } from 'react';
import { markOf, type TChangedMarks } from '@/next/features/settings/changed-mark';
import FoldersGroup from '@/next/features/settings/folders-group';
import {
  configuredText,
  isCustomCheck,
  fixableTogether,
  installActionOfCheck,
  checkLabel,
  shortCheckSub,
  type IMachineCheck,
} from '@/next/features/settings/machine-checks';
import type { IMachineRow } from '@/next/features/settings/machines';
import { Group, SegRow, SetButton, SwitchRow } from '@/next/features/settings/rows';
import { plural, t } from '@/next/i18n';
import {
  DELEGATION_ANSWERS,
  DELEGATION_DELIVERY,
  DELEGATION_MAX_CHILDREN,
  IDLE_STOPS,
  NEXT_PROMPT_MODES,
  type DelegationSettings,
  type IdleStop,
  type MachineAgent,
  type MachineLoad,
  type NextPromptMode,
  type OnOff,
  type Provider,
} from '@/next/protocol/v2';
import type { IDesignEngine } from '@/next/features/designly/api';
import Icon from '@/next/ui/icon';
import LoadFailed from '@/next/ui/load-failed';
import { toast } from '@/next/ui/toast';
import { writeClipboard } from '@/next/core/clipboard';
import { formatBytes } from '@/next/ui/transfer';

export interface IHostsListPageProps {
  rows: readonly IMachineRow[] | null;
  failed?: { reason: string; onRetry: () => void | Promise<unknown> } | null;
  busy: ReadonlySet<string>;
  hubUrl: string | null;
  addOpenDefault?: boolean;
  thisComputer: ReactNode;
  peers: ReactNode;
  below?: (row: IMachineRow) => ReactNode;
  objectActions?: ReactNode;
  marks: TChangedMarks;
  idleStop: IdleStop | null;
  limitContinue: OnOff | null;
  restartContinue: OnOff | null;
  autoTitles: OnOff | null;
  nextPrompt: NextPromptMode | null;
  delegation: DelegationSettings | null;
  onOpenHost: (id: string) => void;
  onMakeMain: (id: string) => void;
  onIdleStop: (value: IdleStop) => void;
  onLimitContinue: (on: boolean) => void;
  onRestartContinue: (on: boolean) => void;
  onAutoTitles: (on: boolean) => void;
  onNextPrompt: (mode: NextPromptMode) => void;
  onDelegation: (value: DelegationSettings) => void;
}

const INSTALL_CMD = 'curl -fsSL https://harnessly.app/install.sh | sh';

export const HostsListPage = ({
  rows,
  failed = null,
  busy,
  hubUrl,
  addOpenDefault = false,
  thisComputer,
  peers,
  below,
  objectActions,
  marks,
  idleStop,
  limitContinue,
  restartContinue,
  autoTitles,
  nextPrompt,
  delegation,
  onOpenHost,
  onMakeMain,
  onIdleStop,
  onLimitContinue,
  onRestartContinue,
  onAutoTitles,
  onNextPrompt,
  onDelegation,
}: IHostsListPageProps) => {
  const [addOpen, setAddOpen] = useState(addOpenDefault);
  const [addTab, setAddTab] = useState<'this' | 'server' | 'cloud'>('this');
  const [copied, setCopied] = useState(false);

  const copyCmd = () => {
    void writeClipboard(INSTALL_CMD).then(
      () => {
        setCopied(true);
        toast(t('next.settings.checks.copied'));
        setTimeout(() => setCopied(false), 1800);
      },
      () => toast(t('next.shellData.noClipboard'), { tone: 'error' }),
    );
  };

  return (
    <>
      <Group>
        {rows === null && failed === null && (
          <div className="hx-set__empty">{t('next.settings.loading')}</div>
        )}
        {rows === null && failed !== null && (
          <LoadFailed title={t('next.load.failed')} reason={failed.reason} onRetry={failed.onRetry} />
        )}
        {rows?.map((row) => (
          <div className="hx-mrow-wrap" key={row.id}>
            <div
              className="hx-mrow hx-set__rowgo"
              data-health={row.online ? 'ok' : 'off'}
              data-main={row.main}
              role="button"
              tabIndex={0}
              onClick={() => onOpenHost(row.id)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' || e.key === ' ') {
                  e.preventDefault();
                  onOpenHost(row.id);
                }
              }}
            >
              <span className="hx-mrow__ic">
                <Icon name="server" size="sm" />
                <span className="hx-mrow__dot" />
              </span>
              <div className="hx-mrow__text">
                <div className="hx-mrow__name">
                  <span className="hx-mrow__nm">{row.name}</span>
                  {row.host !== row.name && <span className="hx-mrow__host">{row.host}</span>}
                </div>
                <div className="hx-mrow__sub">{[row.state, row.agents].filter(Boolean).join(' · ')}</div>
              </div>
              {row.main && <span className="hx-mrow__main">{t('next.settings.machines.main')}</span>}
              {row.canMain && (
                <span onClick={(e) => e.stopPropagation()} onKeyDown={(e) => e.stopPropagation()}>
                  <SetButton tone="ghost" busy={busy.has(row.id)} onClick={() => onMakeMain(row.id)}>
                    {t('next.settings.machines.makeMain')}
                  </SetButton>
                </span>
              )}
              <Icon name="chevron-right" size="sm" className="hx-pk__chev" />
            </div>
            {below?.(row)}
          </div>
        ))}
        <button
          type="button"
          className="hx-set__row hx-set__rowgo"
          aria-expanded={addOpen}
          onClick={() => setAddOpen((v) => !v)}
        >
          <span className="hx-set__pm2-lg">
            <Icon name="plus" size="sm" />
          </span>
          <div className="hx-set__row-text">
            <span className="hx-set__row-label">{t('next.settings.hosts.addTitle')}</span>
          </div>
          <span className="hx-set__rowgo-meta">
            <Icon name={addOpen ? 'chevron-up' : 'chevron-down'} size="sm" />
          </span>
        </button>
      </Group>

      {addOpen && (
        <div className="hx-set__add-pnl">
          <div className="hx-set__seg" role="radiogroup" aria-label={t('next.settings.hosts.addTitle')}>
            {(
              [
                ['this', t('next.settings.hosts.tabThis')],
                ['server', t('next.settings.hosts.tabServer')],
                ...(hubUrl ? ([['cloud', t('next.settings.hosts.tabCloud')]] as const) : []),
              ] as const
            ).map(([id, label]) => (
              <button
                key={id}
                type="button"
                role="radio"
                className="hx-set__seg-item"
                aria-checked={addTab === id}
                onClick={() => setAddTab(id)}
              >
                {label}
              </button>
            ))}
          </div>

          {addTab === 'this' && thisComputer}

          {addTab === 'server' && (
            <>
              <p className="hx-set__row-hint">{t('next.settings.hosts.serverCmd')}</p>
              <div className="hx-set__cmd">
                <code>{INSTALL_CMD}</code>
                <SetButton tone="ghost" onClick={copyCmd}>
                  {copied ? '✓' : t('next.settings.checks.copy')}
                </SetButton>
              </div>
            </>
          )}

          {addTab === 'cloud' && hubUrl && (
            <div className="hx-set__row" style={{ padding: 0 }}>
              <div className="hx-set__row-text">
                <span className="hx-set__row-label">{t('next.settings.nav.hubTitle')}</span>
                <span className="hx-set__row-hint">{t('next.settings.hosts.cloudSub')}</span>
              </div>
              <a className="hx-set__btn" data-tone="primary" href={hubUrl} target="_blank" rel="noreferrer">
                <span className="hx-set__btn-label">{t('next.settings.hosts.openHub')}</span>
              </a>
            </div>
          )}
        </div>
      )}

      {objectActions}

      {/* «For all machines» */}
      <div className="hx-set__group">
        <div className="hx-set__group-title">{t('next.settings.hosts.forAll')}</div>
      </div>

      {peers}

      {(idleStop !== null || limitContinue !== null || restartContinue !== null) && (
        <Group title={t('next.settings.general.work')}>
          {idleStop !== null && (
            <SegRow
              label={t('next.settings.general.idleStop')}
              hint={t('next.settings.general.idleStop.hint')}
              value={idleStop}
              choices={IDLE_STOPS.map((value) => ({
                value,
                label: t(`next.settings.general.idleStop.${value}`),
              }))}
              busy={busy.has('idleStop')}
              mark={markOf(marks, 'runtime.idleStop')}
              onPick={onIdleStop}
            />
          )}
          {limitContinue !== null && (
            <SwitchRow
              label={t('next.settings.general.limitContinue')}
              hint={t('next.settings.general.limitContinue.hint')}
              on={limitContinue === 'on'}
              busy={busy.has('limitContinue')}
              mark={markOf(marks, 'runtime.limitContinue')}
              onChange={onLimitContinue}
            />
          )}
          {restartContinue !== null && (
            <SwitchRow
              label={t('next.settings.general.restartContinue')}
              hint={t('next.settings.general.restartContinue.hint')}
              on={restartContinue === 'on'}
              busy={busy.has('restartContinue')}
              mark={markOf(marks, 'runtime.restartContinue')}
              onChange={onRestartContinue}
            />
          )}
        </Group>
      )}

      {(autoTitles !== null || nextPrompt !== null) && (
        <Group title={t('next.settings.general.chatHelp')}>
          {autoTitles !== null && (
            <SwitchRow
              label={t('next.settings.general.autoTitles')}
              hint={t('next.settings.general.autoTitles.hint')}
              on={autoTitles === 'on'}
              busy={busy.has('autoTitles')}
              mark={markOf(marks, 'runtime.autoTitles')}
              onChange={onAutoTitles}
            />
          )}
          {nextPrompt !== null && (
            <SegRow
              label={t('next.settings.general.nextPrompt')}
              hint={t('next.settings.general.nextPrompt.hint')}
              value={nextPrompt}
              choices={NEXT_PROMPT_MODES.map((value) => ({
                value,
                label: t(`next.settings.general.nextPrompt.${value}`),
              }))}
              busy={busy.has('nextPrompt')}
              mark={markOf(marks, 'runtime.nextPrompt')}
              onPick={onNextPrompt}
            />
          )}
        </Group>
      )}

      <FoldersGroup />

      {delegation !== null && (
        <Group title={t('next.settings.delegation.title')}>
          <SegRow
            label={t('next.settings.delegation.maxChildren')}
            hint={t('next.settings.delegation.hint')}
            value={delegation.maxChildren}
            choices={DELEGATION_MAX_CHILDREN.map((value) => ({ value, label: String(value) }))}
            busy={busy.has('delegation')}
            mark={markOf(marks, 'runtime.delegation.maxChildren')}
            onPick={(maxChildren) => onDelegation({ ...delegation, maxChildren })}
          />
          <SwitchRow
            label={t('next.settings.delegation.anyChat')}
            hint={t('next.settings.delegation.anyChatHint')}
            on={delegation.anyChat}
            busy={busy.has('delegation')}
            mark={markOf(marks, 'runtime.delegation.anyChat')}
            onChange={(anyChat) => onDelegation({ ...delegation, anyChat })}
          />
          <SegRow
            label={t('next.settings.delegation.delivery')}
            hint={t('next.settings.delegation.deliveryHint')}
            value={delegation.delivery ?? 'step'}
            choices={DELEGATION_DELIVERY.map((value) => ({
              value,
              label: t(`next.settings.delegation.delivery.${value}`),
            }))}
            busy={busy.has('delegation')}
            mark={markOf(marks, 'runtime.delegation.delivery')}
            onPick={(delivery) => onDelegation({ ...delegation, delivery })}
          />
          <SegRow
            label={t('next.settings.delegation.answers')}
            hint={t('next.settings.delegation.answersHint')}
            value={delegation.answers ?? 'person'}
            choices={DELEGATION_ANSWERS.map((value) => ({
              value,
              label: t(`next.settings.delegation.answers.${value}`),
            }))}
            busy={busy.has('delegation')}
            mark={markOf(marks, 'runtime.delegation.answers')}
            onPick={(answers) => onDelegation({ ...delegation, answers })}
          />
        </Group>
      )}
    </>
  );
};

const loadTone = (pct: number): 'ok' | 'warn' | 'bad' => (pct >= 85 ? 'bad' : pct >= 70 ? 'warn' : 'ok');

export interface IHostDetailPageProps {
  row: IMachineRow;
  agents: readonly MachineAgent[];
  load?: MachineLoad | null;
  designEngine?: IDesignEngine | null;
  checks: readonly IMachineCheck[];
  checksView: ReactNode;
  toolsView?: ReactNode;
  moveCard: ReactNode;
  busyMain: boolean;
  onBack: () => void;
  onMakeMain: () => void;
  onFixAll?: () => void;
  onOpenAgent: (provider: Provider) => void;
  installingIds?: ReadonlySet<string>;
  onInstallItem?: (id: string, fallbackCommand?: string) => void;
  onCopyCommand?: (command: string) => void;
}

// All icon names here MUST exist in web/app/next/styles/icons.css (missing icon renders as a solid square).
const iconForCheck = (c: IMachineCheck): string => {
  const id = c.id.toLowerCase();
  if (isCustomCheck(c)) return c.ok ? 'circle-check' : 'triangle-alert';
  if (id === 'tmux') return 'terminal';
  if (id === 'git') return 'git-branch';
  if (id === 'git_identity') return 'user';
  if (id === 'cli') return 'square-terminal';
  if (id === 'local_bin_path') return 'folder';
  if (id === 'linger') return 'activity';
  if (id === 'ffmpeg') return 'film';
  if (id === 'voice_engine') return 'mic';
  if (id === 'voice_download') return 'audio-lines';
  if (id === 'disk') return 'hard-drive';
  if (id === 'apps_boundary' || id === 'apps_boundary_kernel') return c.ok ? 'shield-check' : 'shield-x';
  if (id === 'preview_dns') return 'globe';
  if (id === 'agent_cli') return 'cpu';
  if (id.includes('browser') || id.includes('chrome')) return 'agent-browser';
  return c.ok ? 'circle-check' : 'triangle-alert';
};

// Internal diagnostic probes & checks duplicated by the Agents section above (or browser-only checks).
const SKIP_ENV_CHECKS = new Set([
  'https',
  'mic',
  'pane_shell',
  'pane_program',
  'pane_keys',
  'launch_env_reserved',
  'installation_peers_off',
  'installation_setup_off',
  'installation_deviation',
]);

const isInternalProbeCheck = (c: IMachineCheck): boolean => {
  // The installation's own checks may be called anything, and are there to be seen.
  if (isCustomCheck(c)) return false;
  const id = c.id.toLowerCase();
  if (SKIP_ENV_CHECKS.has(id)) return true;
  if (
    id.includes('version') ||
    id.includes('baseline') ||
    id.includes('screen') ||
    id.includes('fresh') ||
    id.includes('claude') ||
    id.includes('codex') ||
    id.includes('antigravity') ||
    id.startsWith('pane_')
  ) {
    return true;
  }
  return false;
};

const checkTitle = (c: IMachineCheck): string => {
  const said = configuredText(c, 'title');
  if (said) return said;
  if (c.id === 'tmux') return 'tmux';
  if (c.id === 'git') return 'Git';
  if (c.id === 'cli') return 'CLI';
  if (c.id === 'ffmpeg') return 'ffmpeg';
  if (c.id === 'voice_engine') return t('next.settings.hosts.tool.voice');
  if (c.id === 'apps_boundary' || c.id === 'apps_boundary_kernel')
    return t('next.settings.hosts.tool.isolation');
  if (c.id === 'preview_dns') return t('next.settings.hosts.tool.previewDns');
  if (c.id === 'git_identity') return t('next.settings.hosts.tool.gitIdentity');
  if (c.id === 'local_bin_path') return 'PATH ~/.local/bin';
  if (c.id === 'linger') return t('next.settings.hosts.tool.linger');
  if (c.id === 'disk') return t('next.settings.hosts.disk');
  if (c.id === 'agent_cli') return t('next.settings.hosts.tool.agentCli');
  return checkLabel(c);
};

export const HostDetailPage = ({
  row,
  agents,
  load = null,
  designEngine = null,
  checks,
  checksView,
  toolsView,
  moveCard,
  busyMain,
  onBack,
  onMakeMain,
  onFixAll,
  onOpenAgent,
  installingIds,
  onInstallItem,
  onCopyCommand,
}: IHostDetailPageProps) => {
  const [envFilter, setEnvFilter] = useState<'all' | 'ok' | 'missing'>('all');
  const issues = checks.filter((c) => !c.ok);
  const fixableCount = fixableTogether(checks).length;

  const cpuPct = load ? Math.min(100, Math.max(0, Math.round(load.cpu * 100))) : null;
  const memPct =
    load && load.memTotal > 0
      ? Math.min(100, Math.max(0, Math.round((load.memUsed / load.memTotal) * 100)))
      : null;
  const diskUsed = load && load.diskTotal > 0 ? Math.max(0, load.diskTotal - load.diskFree) : 0;
  const diskPct =
    load && load.diskTotal > 0
      ? Math.min(100, Math.max(0, Math.round((diskUsed / load.diskTotal) * 100)))
      : null;

  const envAgents = (['claude', 'codex', 'antigravity'] as const).map((provider) => {
    const a = agents.find((x) => x.provider === provider);
    const st: 'ok' | 'auth' | 'missing' =
      !a || a.status === 'missing' ? 'missing' : a.status === 'login-required' ? 'auth' : 'ok';
    const label = provider === 'claude' ? 'Claude Code' : provider === 'codex' ? 'Codex' : 'Antigravity';
    const ver = a?.version ? ` · ${a.version}` : '';
    const sub =
      st === 'ok'
        ? `${plural(a?.models.length ?? 0, 'next.extProviders.models')}${ver}`
        : st === 'auth'
          ? t('next.settings.hosts.needAuth')
          : t('next.settings.hosts.notInstalled');
    return { provider, st, label, sub };
  });

  const envTools: {
    id: string;
    icon: string;
    label: string;
    sub: string;
    tip?: string;
    st: 'ok' | 'missing';
    installId?: string;
    installKind?: 'install' | 'fix';
    /** The installation's words for the button. */
    button?: string;
    fixCommand?: string;
  }[] = [];
  if (designEngine) {
    envTools.push({
      id: 'chrome',
      icon: 'globe',
      label: t('next.settings.design.chrome'),
      sub: t(designEngine.chrome ? 'next.settings.design.installed' : 'next.settings.design.missing'),
      st: designEngine.chrome ? 'ok' : 'missing',
      installId: designEngine.chrome ? undefined : 'install:chrome',
      installKind: 'install',
    });
    // This row stands for the check of the same id, so it says what the installation says of it.
    const ffmpeg = checks.find((c) => c.id === 'ffmpeg');
    envTools.push({
      id: 'ffmpeg',
      icon: 'film',
      label: (ffmpeg && configuredText(ffmpeg, 'title')) || t('next.settings.design.ffmpeg'),
      sub:
        (!designEngine.ffmpeg && ffmpeg && configuredText(ffmpeg, 'description')) ||
        t(designEngine.ffmpeg ? 'next.settings.design.installed' : 'next.settings.design.missing'),
      button: ffmpeg && configuredText(ffmpeg, 'button'),
      st: designEngine.ffmpeg ? 'ok' : 'missing',
      installId: designEngine.ffmpeg ? undefined : 'install:ffmpeg',
      installKind: 'install',
    });
    envTools.push({
      id: 'design-engine',
      icon: 'layers',
      label: t('next.settings.design.engine'),
      sub:
        designEngine.source === 'vendor' && designEngine.release
          ? designEngine.release
          : t(`next.settings.design.${designEngine.source}`),
      st: 'ok',
    });
  }
  const seenTool = new Set(envTools.map((x) => x.id));
  for (const c of checks) {
    if (isInternalProbeCheck(c) || seenTool.has(c.id)) continue;
    seenTool.add(c.id);
    const act = installActionOfCheck(c);
    envTools.push({
      id: c.id,
      icon: iconForCheck(c),
      label: checkTitle(c),
      sub: shortCheckSub(c),
      tip: c.detail || undefined,
      st: c.ok ? 'ok' : 'missing',
      installId: act?.id,
      installKind: act?.kind,
      button: configuredText(c, 'button'),
      fixCommand: !c.ok && c.fixCommand ? c.fixCommand : undefined,
    });
  }

  const filterMatch = (st: 'ok' | 'auth' | 'missing') =>
    envFilter === 'all' || (envFilter === 'ok' ? st === 'ok' : st !== 'ok');
  const shownAgents = envAgents.filter((a) => filterMatch(a.st));
  const shownTools = envTools.filter((tool) => filterMatch(tool.st));
  const envTotal = envAgents.length + envTools.length;
  // The ring counts what the list under it shows, and a failed check the list leaves out.
  const hiddenIssues = issues.filter(isInternalProbeCheck).length;
  const total = Math.max(1, envTotal + hiddenIssues);
  const ready = [...envAgents, ...envTools].filter((x) => x.st === 'ok').length;
  const pct = Math.round((ready / total) * 100);

  return (
    <>
      <button type="button" className="hx-set__subback" onClick={onBack}>
        <Icon name="chevron-left" size="sm" />
        <span>{t('next.settings.hosts.allMachines')}</span>
      </button>

      <div className="hx-set__row" style={{ paddingLeft: 0, paddingRight: 0 }}>
        <span className="hx-mrow__ic">
          <Icon name="server" size="sm" />
          <span className="hx-mrow__dot" />
        </span>
        <div className="hx-set__row-text">
          <span className="hx-set__row-label" style={{ fontSize: 16, fontWeight: 600 }}>
            {row.name}
            {row.main && (
              <span className="hx-mrow__main" style={{ marginLeft: 8 }}>
                {t('next.settings.machines.main')}
              </span>
            )}
          </span>
          <span className="hx-set__row-hint">
            {[row.state, row.host !== row.name ? row.host : ''].filter(Boolean).join(' · ')}
          </span>
        </div>
        {row.canMain && (
          <SetButton tone="ghost" busy={busyMain} onClick={onMakeMain}>
            {t('next.settings.hosts.makeMain')}
          </SetButton>
        )}
      </div>

      {/* Health ring */}
      <section className="hx-set__vh">
        <span
          className="hx-set__vh-ring"
          style={{ '--pct': pct } as React.CSSProperties}
          aria-label={`${ready} / ${total}`}
        >
          <b>{ready}</b>
          <em>{t('next.settings.hosts.of', { n: total })}</em>
        </span>
        <div className="hx-set__vh-t">
          <b>
            {issues.length === 0
              ? t('next.settings.hosts.healthOk')
              : t('next.settings.hosts.healthIssues', { n: issues.length })}
          </b>
          <span>{t('next.settings.hosts.envNote')}</span>
        </div>
        {fixableCount > 0 && onFixAll && (
          <SetButton tone="primary" onClick={onFixAll}>
            {t('next.settings.hosts.fixAll', { n: fixableCount })}
          </SetButton>
        )}
      </section>

      {/* Live machine load (CPU / RAM / Disk, board #139) */}
      {load && cpuPct !== null && memPct !== null && diskPct !== null && (
        <div className="hx-set__group">
          <div className="hx-set__group-title">{t('next.settings.hosts.load')}</div>
          <div className="hx-set__vmload">
            <div className="hx-set__vmload-c" data-tone={loadTone(cpuPct)}>
              <div className="hx-set__vmload-h">
                <span>CPU</span>
                <b>{`${cpuPct}%`}</b>
              </div>
              <div className="hx-set__vmload-bar">
                <i style={{ width: `${cpuPct}%` }} />
              </div>
              <small>
                {load.busyAgents > 0
                  ? t('next.settings.hosts.busyAgents', { n: load.busyAgents })
                  : t('next.settings.hosts.free')}
              </small>
            </div>
            <div className="hx-set__vmload-c" data-tone={loadTone(memPct)}>
              <div className="hx-set__vmload-h">
                <span>{t('next.settings.hosts.memory')}</span>
                <b>{`${memPct}%`}</b>
              </div>
              <div className="hx-set__vmload-bar">
                <i style={{ width: `${memPct}%` }} />
              </div>
              <small>
                {t('next.settings.hosts.usedOf', {
                  used: formatBytes(load.memUsed),
                  total: formatBytes(load.memTotal),
                })}
              </small>
            </div>
            <div className="hx-set__vmload-c" data-tone={loadTone(diskPct)}>
              <div className="hx-set__vmload-h">
                <span>{t('next.settings.hosts.disk')}</span>
                <b>{`${diskPct}%`}</b>
              </div>
              <div className="hx-set__vmload-bar">
                <i style={{ width: `${diskPct}%` }} />
              </div>
              <small>
                {t('next.settings.hosts.freeOf', {
                  free: formatBytes(load.diskFree),
                  total: formatBytes(load.diskTotal),
                })}
              </small>
            </div>
          </div>
        </div>
      )}

      {checksView}
      {moveCard}

      {/* Machine environment: agents + all machine tools in one filterable grid (board #139) */}
      <div className="hx-set__group">
        <div className="hx-env-head">
          <div className="hx-set__group-title" style={{ margin: 0 }}>
            {`${t('next.settings.hosts.env')} · ${envTotal}`}
          </div>
          <div className="hx-set__seg" role="radiogroup" aria-label={t('next.settings.hosts.env')}>
            {(
              [
                ['all', t('next.settings.hosts.filterAll')],
                ['ok', t('next.settings.hosts.filterOk')],
                ['missing', t('next.settings.hosts.filterMissing')],
              ] as const
            ).map(([id, text]) => (
              <button
                key={id}
                type="button"
                className="hx-set__seg-item"
                role="radio"
                aria-checked={envFilter === id}
                onClick={() => setEnvFilter(id)}
              >
                {text}
              </button>
            ))}
          </div>
        </div>
        {shownAgents.length > 0 && (
          <div className="hx-lk__cat">
            <div className="hx-set__cat-t">{t('next.settings.hosts.agents')}</div>
            <div className="hx-set__envg">
              {shownAgents.map((a) => {
                const installId = `install:${a.provider}`;
                const busy = Boolean(installingIds?.has(installId));
                if (a.st === 'missing' && onInstallItem) {
                  return (
                    <div
                      key={a.provider}
                      role="button"
                      tabIndex={0}
                      className="hx-set__envt"
                      data-st={busy ? 'busy' : a.st}
                      onClick={() => onOpenAgent(a.provider)}
                      onKeyDown={(e) => {
                        // Not a key pressed on the tile's own button.
                        if (e.target === e.currentTarget && (e.key === 'Enter' || e.key === ' ')) {
                          e.preventDefault();
                          onOpenAgent(a.provider);
                        }
                      }}
                    >
                      <span className="hx-set__pm2-lg">
                        <i className="hx-agent" data-agent={a.provider} aria-hidden="true" />
                      </span>
                      <span className="hx-set__envt-t">
                        <b>{a.label}</b>
                        <em>{busy ? t('next.settings.installing') : a.sub}</em>
                      </span>
                      <button
                        type="button"
                        className="hx-set__envt-act"
                        disabled={busy}
                        onClick={(e) => {
                          e.stopPropagation();
                          onInstallItem(installId);
                        }}
                      >
                        {busy ? t('next.settings.installing') : t('next.settings.install')}
                      </button>
                    </div>
                  );
                }
                return (
                  <button
                    key={a.provider}
                    type="button"
                    className="hx-set__envt"
                    data-st={a.st}
                    onClick={() => onOpenAgent(a.provider)}
                  >
                    <span className="hx-set__pm2-lg">
                      <i className="hx-agent" data-agent={a.provider} aria-hidden="true" />
                    </span>
                    <span className="hx-set__envt-t">
                      <b>{a.label}</b>
                      <em>{a.sub}</em>
                    </span>
                  </button>
                );
              })}
            </div>
          </div>
        )}
        {shownTools.length > 0 && (
          <div className="hx-lk__cat">
            <div className="hx-set__cat-t">{t('next.settings.hosts.tools')}</div>
            <div className="hx-set__envg">
              {shownTools.map((tool) => {
                const busy = Boolean(tool.installId && installingIds?.has(tool.installId));
                const canInstall = tool.st === 'missing' && Boolean(tool.installId && onInstallItem);
                const canCopy =
                  !canInstall && tool.st === 'missing' && Boolean(tool.fixCommand && onCopyCommand);
                return (
                  <div
                    key={tool.id}
                    className="hx-set__envt"
                    data-st={busy ? 'busy' : tool.st}
                    title={tool.tip ?? tool.sub}
                  >
                    <span className="hx-set__pm2-lg">
                      <Icon name={tool.icon} size="sm" />
                    </span>
                    <span className="hx-set__envt-t">
                      <b>{tool.label}</b>
                      <em>{busy ? t('next.settings.installing') : tool.sub}</em>
                    </span>
                    {canInstall && tool.installId && (
                      <button
                        type="button"
                        className="hx-set__envt-act"
                        disabled={busy}
                        onClick={() => onInstallItem?.(tool.installId!, tool.fixCommand)}
                      >
                        {busy
                          ? t('next.settings.installing')
                          : tool.button ||
                            t(
                              tool.installKind === 'fix'
                                ? 'next.settings.checks.fix'
                                : 'next.settings.install',
                            )}
                      </button>
                    )}
                    {canCopy && tool.fixCommand && (
                      <button
                        type="button"
                        className="hx-set__envt-act"
                        data-tone="ghost"
                        onClick={() => onCopyCommand?.(tool.fixCommand!)}
                      >
                        <Icon name="copy" size="sm" />
                      </button>
                    )}
                  </div>
                );
              })}
            </div>
          </div>
        )}
      </div>

      {toolsView}
    </>
  );
};
