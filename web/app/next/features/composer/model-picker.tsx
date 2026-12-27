// Redesigned model selector popover (Sinopia board #141 «Выбор модели — проще» + existing effort slider per owner's
// feedback): single-column 340px popover with sliding panes: Main -> Model (quick access) -> All models -> Provider,
// Quick access drag-to-reorder editor, and VM picker.
import {
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from 'react';
import { useStore } from '@/next/core/store';
import { initialPrefsPending } from '@/next/stores/me';
import {
  agentKey,
  AGY_ADVANCED_MODES,
  AGY_MAIN_MODES,
  AGY_MODE_ICON,
  choiceAgentKey,
  effortHint,
  effortLabel,
  unavailableNote,
  waitingChoice,
  catalogNote,
  modelLine,
  modelName,
  modelOf,
  withModel,
  type AgyMode,
  type IModelChoice,
  type IPickerAgent,
} from '@/next/features/composer/agents';
import { useProviderMedia, type ProviderMedia } from '@/next/features/composer/provider-media';
import { choiceKey } from '@/next/features/composer/multi-model';
import {
  QUICK_MODELS_STORAGE_KEY,
  loadQuickModels,
  quickModelKey,
  resolveQuickEntries,
  saveQuickModels,
  splitProviderModels,
} from '@/next/features/composer/quick-models';
import {
  EFFORTS,
  PERMISSION_MODES,
  type AgentModel,
  type MachineId,
  type Effort,
  type PermissionMode,
} from '@/next/protocol/v2';
import Icon from '@/next/ui/icon';
import { useNow } from '@/next/features/limits/use-now';
import {
  clockOf,
  leftOf,
  limitsOfOwner,
  modelLimits,
  limitsOwnerOf,
  resetClock,
  span,
  windowName,
  windowsOf,
  type LimitsView,
  type LimitWindow,
  type MachineLimits,
  type WindowKind,
} from '@/next/features/limits/model';
import Tooltip from '@/next/ui/tooltip';
import { useOnePopover } from '@/next/ui/one-popover';
import { usePresentFlag } from '@/next/ui/presence';
import { useGlide } from '@/next/ui/use-glide';
import type { IMachineChoice } from '@/next/features/sidebar/types';
import { t } from '@/next/i18n';
import { useCoverField } from '@/next/stores/field-cover';
import '@/next/styles/composer.css';
import '@/next/styles/picker.css';
import {
  countUse,
  priceLine,
  readVendorPrefs,
  shortLabel,
  toggleStar,
  vendorGroups,
  vendorOf,
  writeVendorPrefs,
  type IVendorPrefs,
} from '@/next/features/composer/vendor-groups';
import {
  groupOfKey,
  openAIMode,
  openAIChoices,
  OPENAI,
  OPENAI_MODE,
  pickerGroups,
  type IPickerGroup,
  type TOpenAIMode,
} from '@/next/features/composer/picker-groups';

const POP_GAP = 10;
const POP_EDGE = 8;
const POP_MIN = 160;
const POP_OFFSET_X = -4;
const POP_WIDTH = 340;
const EXIT_MS = 220;

export const visibleBounds = (from: HTMLElement | null) => {
  let top = 0;
  let bottom = window.innerHeight;
  for (let el = from?.parentElement ?? null; el && el !== document.body; el = el.parentElement) {
    const style = getComputedStyle(el);
    if (!/(hidden|clip|auto|scroll)/.test(style.overflowY)) continue;
    const box = el.getBoundingClientRect();
    top = Math.max(top, box.top);
    bottom = Math.min(bottom, box.bottom);
  }
  return { top, bottom };
};

export const horizontalBounds = (from: HTMLElement | null) => {
  let left = 0;
  let right = window.innerWidth;
  for (let el = from?.parentElement ?? null; el && el !== document.body; el = el.parentElement) {
    const style = getComputedStyle(el);
    if (!/(hidden|clip|auto|scroll)/.test(style.overflowX)) continue;
    const box = el.getBoundingClientRect();
    left = Math.max(left, box.left);
    right = Math.min(right, box.right);
  }
  return { left, right };
};

export const clampPopoverLeft = (
  anchorLeft: number,
  popWidth: number,
  viewLeft: number,
  viewRight: number,
  defaultOffset = POP_OFFSET_X,
  edge = POP_EDGE,
) => {
  const minLeft = viewLeft + edge;
  const maxLeft = Math.max(minLeft, viewRight - edge - popWidth);
  const clamped = Math.max(minLeft, Math.min(anchorLeft + defaultOffset, maxLeft));
  return clamped - anchorLeft;
};

const VIEW = {
  main: 'main',
  models: 'models',
  edit: 'edit',
  all: 'all',
  prov: 'prov',
  vm: 'vm',
  agyAdvanced: 'agyAdvanced',
  switch: 'switch',
} as const;
type TView = (typeof VIEW)[keyof typeof VIEW];

const VIEW_ORDER: Record<TView, number> = {
  main: 0,
  vm: 1,
  agyAdvanced: 1,
  models: 1,
  edit: 2,
  all: 2,
  prov: 3,
  switch: 4,
};

export interface IProviderAccountWindow {
  kind: string;
  usedPct: number;
  resetsAt: number;
}

export interface IProviderAccount {
  id: string;
  provider: string;
  profile?: string;
  machineId: string;
  machineName: string;
  online: boolean;
  name: string;
  plan?: string;
  leftPct?: number;
  resetsAt?: number;
  windows?: readonly IProviderAccountWindow[];
}

export interface IPickerAccounts {
  list: readonly IProviderAccount[];
  selectedId: string;
  active: IProviderAccount | null;
  isAuto: boolean;
  onPick: (id: string) => void;
  /** Short active account name per provider/profile key (only populated where >1 account exists). */
  labelByKey: Readonly<Record<string, string>>;
}

export type TQuickHandoffMode = 'note' | 'history' | 'link';

export type ConnectProviderId =
  'claude' | 'openai' | 'antigravity' | 'kimi' | 'qwen' | 'glm' | 'deepseek' | 'other';

const CONNECT_PROVIDERS: readonly {
  id: Exclude<ConnectProviderId, 'other'>;
  label: string;
  mark: string;
  connected: (groups: readonly IPickerGroup[]) => boolean;
}[] = [
  {
    id: 'claude',
    label: 'Claude',
    mark: 'claude',
    connected: (gs) => gs.some((g) => g.agent?.provider === 'claude' && !g.agent.profile),
  },
  {
    id: 'openai',
    label: 'OpenAI',
    mark: 'codex',
    connected: (gs) => gs.some((g) => g.key === OPENAI || g.agent?.provider === 'codex'),
  },
  {
    id: 'antigravity',
    label: 'Antigravity',
    mark: 'antigravity',
    connected: (gs) => gs.some((g) => g.agent?.provider === 'antigravity'),
  },
  {
    id: 'kimi',
    label: 'Kimi Code',
    mark: 'kimi',
    connected: (gs) =>
      gs.some(
        (g) =>
          (g.agent && agentMark(g.agent) === 'kimi') ||
          g.agent?.profile?.toLowerCase().includes('kimi') ||
          g.agent?.short.toLowerCase().includes('kimi'),
      ),
  },
  {
    id: 'qwen',
    label: 'Qwen',
    mark: 'qwen',
    connected: (gs) =>
      gs.some(
        (g) =>
          (g.agent && agentMark(g.agent) === 'qwen') ||
          g.agent?.profile?.toLowerCase().includes('qwen') ||
          g.agent?.short.toLowerCase().includes('qwen'),
      ),
  },
  {
    id: 'glm',
    label: 'GLM',
    mark: 'glm',
    connected: (gs) =>
      gs.some(
        (g) =>
          (g.agent && agentMark(g.agent) === 'glm') ||
          g.agent?.profile?.toLowerCase().includes('glm') ||
          g.agent?.short.toLowerCase().includes('glm'),
      ),
  },
  {
    id: 'deepseek',
    label: 'DeepSeek',
    mark: 'deepseek',
    connected: (gs) =>
      gs.some(
        (g) =>
          (g.agent && agentMark(g.agent) === 'deepseek') ||
          g.agent?.profile?.toLowerCase().includes('deepseek') ||
          g.agent?.short.toLowerCase().includes('deepseek'),
      ),
  },
];

export interface IModelPickerProps {
  value: IModelChoice;
  agents: readonly IPickerAgent[];
  locked: boolean;
  busy?: boolean;
  blocked?: string | null;
  offersUltracode?: boolean;
  effortAsked?: Effort | null;
  ultracodeAsked?: boolean | null;
  fastAsked?: boolean | null;
  permissionAsked?: PermissionMode | null;
  runsIn?: PermissionMode | null;
  onChange: (choice: IModelChoice) => void;
  mediaMachine?: MachineId | null;
  onMediaPick?: (media: ProviderMedia) => void;
  multi?: { chosen: readonly IModelChoice[]; onToggle: (choice: IModelChoice) => void };
  inPlace?: {
    chat: string;
    agents: readonly IPickerAgent[];
    disabled: boolean;
    onConfirm: (target: IPickerAgent, model: string, effort: Effort | null) => Promise<void>;
  };
  handoff?: {
    agents: readonly IPickerAgent[];
    onPick: (target: IPickerAgent, model: AgentModel) => void;
    onQuickHandoff?: (target: IPickerAgent, model: AgentModel, mode: TQuickHandoffMode) => Promise<void>;
  } | null;
  machine?: {
    current: string;
    choices: readonly IMachineChoice[];
    onPick: (id: string) => void;
  } | null;
  accounts?: IPickerAccounts | null;
  extra?: IPickerExtra | null;
  limits?: LimitsView | null;
  /** Full per-machine limits map so every provider row in the Models list shows its own ring chip. */
  allLimits?: MachineLimits | null;
  onConnectProvider?: (id: ConnectProviderId) => void;
}

export interface IPickerExtra {
  label: string;
  sub: string;
  models: readonly { id: string; label: string }[] | null;
  signIn: ReactNode;
  onPick: (model: string | null, opts?: { voice?: boolean }) => void;
}

const EXTRA_KEY = '~chat';

const stopsOf = (model: AgentModel | null): Effort[] =>
  model ? EFFORTS.filter((effort) => model.efforts.includes(effort)) : [];

const ULTRACODE_WAITS = {
  on: 'next.picker.ultracodeWaitsOn',
  off: 'next.picker.ultracodeWaitsOff',
} as const;
const FAST_WAITS = { on: 'next.picker.fastWaitsOn', off: 'next.picker.fastWaitsOff' } as const;

const PERMISSION_ICON: Readonly<Record<PermissionMode, string>> = {
  plan: 'list-checks',
  ask: 'shield-question',
  bypass: 'rocket',
} as const;

const MODE_ICON: Readonly<Record<TOpenAIMode, string>> = {
  harnessly: 'sparkles',
  codex: 'square-terminal',
  chat: 'message-square',
};

const agentMark = (a: Pick<IPickerAgent, 'provider' | 'vendor'>): string => a.vendor ?? a.provider;

const LEAD_EASE = '340ms cubic-bezier(0.3, 1.25, 0.5, 1)';
const TRAIL_EASE = '500ms cubic-bezier(0.3, 1.15, 0.5, 1) 50ms';
const EFFORT_PILL_W = 70;

// The thumbs move by two registered custom properties (picker.css, @property): the distance of the thumb's left edge
// from the track's left and of its right edge from the track's right. Each eases on its own, so the leading edge
// runs ahead and the trailing one catches up (the stretch of board #141), and they draw the thumb through clip-path
// and transform: no box is laid out again on a frame.
const thumbTransition = (dir: number): string =>
  dir < 0
    ? `--hx-th-l ${LEAD_EASE}, --hx-th-r ${TRAIL_EASE}, transform 250ms ease`
    : `--hx-th-r ${LEAD_EASE}, --hx-th-l ${TRAIL_EASE}, transform 250ms ease`;

const stretchThumbStyle = (i: number, n: number, dir: number): CSSProperties =>
  ({
    '--hx-th-l': `${(i / n) * 100}%`,
    '--hx-th-r': `${((n - i - 1) / n) * 100}%`,
    transition: thumbTransition(dir),
  }) as CSSProperties;

/** The effort pill: EFFORT_PILL_W wide, centred on its stop, pressed to the track's ends at the first and last stop. */
const effortThumbStyle = (k: number, n: number, dir: number): CSSProperties => {
  const w = EFFORT_PILL_W;
  const l =
    k <= 0 ? '0px' : k >= n - 1 ? `calc(100% - ${w}px)` : `calc(${((k + 0.5) / n) * 100}% - ${w / 2}px)`;
  const r =
    k >= n - 1 ? '0px' : k <= 0 ? `calc(100% - ${w}px)` : `calc(${(1 - (k + 0.5) / n) * 100}% - ${w / 2}px)`;
  return { '--hx-th-l': l, '--hx-th-r': r, transition: thumbTransition(dir) } as CSSProperties;
};

const formatReset = (resetsAt: number, nowSec: number): string => {
  if (!Number.isFinite(resetsAt) || resetsAt <= 0) return '';
  return clockOf(resetsAt, resetsAt - nowSec >= 22 * 3600);
};

/** The card's reset line: «через 2 ч 10 мин» for the 5-hour window, «ср 07:59» for a week, a date for a month. */
const resetLine = (kind: WindowKind, resetsAt: number, nowSec: number): string => {
  if (!Number.isFinite(resetsAt) || resetsAt <= 0) return '';
  if (kind === 'five_hour') return t('next.picker.limitsResetIn', { span: span(resetsAt - nowSec) });
  return t('next.picker.limitsReset', { reset: resetClock(kind, resetsAt) });
};

const toEpochSec = (ts: number | null | undefined): number | undefined => {
  if (typeof ts !== 'number' || !Number.isFinite(ts) || ts <= 0) return undefined;
  if (ts > 1e14) return ts / 1e6;
  if (ts > 1e11) return ts / 1e3;
  return ts;
};

const formatTimeHHMM = (tsSec: number): string => {
  const sec = toEpochSec(tsSec);
  if (sec === undefined) return '';
  return clockOf(sec, false);
};

const accountWindowsOf = (a: IProviderAccount): { kind: WindowKind; window: LimitWindow }[] => {
  if (a.windows && a.windows.length > 0) {
    return a.windows.map((w) => {
      const kind: WindowKind =
        w.kind === 'five_hour' ? 'five_hour' : w.kind === 'month' ? 'month' : 'seven_day';
      return { kind, window: { usedPct: w.usedPct, resetsAt: w.resetsAt, forecast: null } };
    });
  }
  if (a.leftPct !== undefined) {
    return [
      {
        kind: 'seven_day',
        window: {
          usedPct: Math.max(0, Math.min(100, 100 - a.leftPct)),
          resetsAt: a.resetsAt ?? 0,
          forecast: null,
        },
      },
    ];
  }
  return [];
};

const LimitRingChip = ({
  name,
  windows,
  nowSec,
  mini = false,
  flat = false,
  accountLabel,
  updatedAt,
}: {
  name: string;
  windows: readonly { kind: WindowKind; window: LimitWindow }[];
  nowSec: number;
  mini?: boolean;
  flat?: boolean;
  accountLabel?: string;
  updatedAt?: number;
}) => {
  if (windows.length === 0) return null;
  const left = (w: LimitWindow) => Math.max(0, leftOf(w));
  const lvl = (w: LimitWindow): 'out' | 'warn' | 'ok' => {
    const l = left(w);
    return l <= 0 ? 'out' : l <= 10 ? 'warn' : 'ok';
  };
  const top = [...windows].sort((a, b) => b.window.usedPct - a.window.usedPct)[0];
  const minLeft = left(top.window);
  const topLvl = lvl(top.window);
  const out = minLeft <= 0;
  const warn = !out && minLeft <= 10;
  const reset = top.window.resetUnknown ? '' : formatReset(top.window.resetsAt, nowSec);
  const label = out ? (reset ? t('next.picker.limitsUntil', { time: reset }) : '0%') : `${minLeft}%`;
  const tipParts = windows.map((w) => `${windowName(w.kind)}: ${left(w.window)}%`);
  const tipLabel = `${name} · ${tipParts.join(' · ')}`;
  const updatedStr = updatedAt === undefined ? '' : formatTimeHHMM(updatedAt);
  const footParts = [
    accountLabel,
    updatedStr ? t('next.picker.limitsUpdatedAt', { time: updatedStr }) : '',
  ].filter(Boolean);
  const tipCard = (
    <div className="hx-ltip">
      <div className="hx-ltip__h">
        <span className="hx-ltip__ttl2">{t('next.picker.limitsCardTitle', { agent: name })}</span>
        <span className={`hx-ltip__big hx-ltip__big--${topLvl}`}>{minLeft}%</span>
      </div>
      {windows.map((w) => {
        const rem = left(w.window);
        const wLvl = lvl(w.window);
        const r = rem <= 0 && !w.window.resetUnknown ? formatReset(w.window.resetsAt, nowSec) : '';
        const line = w.window.resetUnknown
          ? t('next.limits.resetUnknown')
          : rem <= 0
            ? ''
            : resetLine(w.kind, w.window.resetsAt, nowSec);
        return (
          <div key={w.kind}>
            <div className="hx-ltip__top">
              <span>{windowName(w.kind)}</span>
              <span className={`hx-ltip__p hx-ltip__p--${wLvl}`}>{rem}%</span>
            </div>
            <div className="hx-ltip__bar">
              <i className={`hx-ltip__f--${wLvl}`} style={{ width: `${rem}%` }} />
            </div>
            {(r || line) && (
              <div className="hx-ltip__rs">{r ? t('next.picker.limitsAvailable', { reset: r }) : line}</div>
            )}
          </div>
        );
      })}
      {footParts.length > 0 && (
        <div className="hx-ltip__ft">
          <Icon name="clock" size="sm" />
          <span>{footParts.join(' · ')}</span>
        </div>
      )}
    </div>
  );
  const cls = `hx-pk__lim${mini ? ' hx-pk__lim--mini' : ''}${flat ? ' hx-pk__lim--flat' : ''}${out ? ' hx-pk__lim--out' : warn ? ' hx-pk__lim--warn' : ''}`;
  const r = 6;
  const c = 2 * Math.PI * r;
  const dash = `${((minLeft / 100) * c).toFixed(2)} ${c.toFixed(2)}`;
  return (
    <Tooltip label={tipLabel} content={tipCard}>
      <span className={cls}>
        <span className="hx-pk__lim-in">
          <svg viewBox="0 0 16 16" aria-hidden="true">
            <circle className="hx-pk__lim-t" cx="8" cy="8" r={r} />
            <circle
              className={`hx-pk__lim-v hx-pk__lim-v--${topLvl}`}
              cx="8"
              cy="8"
              r={r}
              style={{ strokeDasharray: dash }}
            />
          </svg>
          <span className="hx-pk__lim-n">{label}</span>
        </span>
      </span>
    </Tooltip>
  );
};

type HintRow = readonly [string, string];

const InfoHintIcon = ({ text, rows = [] }: { text?: string; rows?: readonly HintRow[] }) => {
  const label = [...rows.map(([name, description]) => name + ' — ' + description), text]
    .filter(Boolean)
    .join('\n');
  return (
    <Tooltip
      tappable
      label={label}
      content={
        <span className="hx-pk-help">
          {rows.map(([name, description]) => (
            <span key={name}>
              <strong>{name}</strong>
              {description}
            </span>
          ))}
          {text && <span>{text}</span>}
        </span>
      }
    >
      <span
        className="hx-pk__qh"
        role="button"
        tabIndex={0}
        aria-label={label}
        onKeyDown={(e) => {
          if (e.key === 'Enter' || e.key === ' ') {
            e.preventDefault();
            e.stopPropagation();
            e.currentTarget.click();
          }
        }}
        onClick={(e) => e.stopPropagation()}
      >
        <Icon name="circle-question-mark" size="sm" />
      </span>
    </Tooltip>
  );
};

const ModelPicker = ({
  value,
  agents,
  locked,
  busy,
  blocked,
  offersUltracode = true,
  effortAsked,
  ultracodeAsked = null,
  fastAsked = null,
  permissionAsked = null,
  runsIn = null,
  onChange,
  mediaMachine,
  onMediaPick,
  multi,
  inPlace,
  handoff = null,
  machine = null,
  accounts = null,
  extra = null,
  limits = null,
  allLimits = null,
  onConnectProvider,
}: IModelPickerProps) => {
  const [open, setOpen] = useState(false);
  const media = useProviderMedia(mediaMachine);
  useCoverField(open);
  const [view, setView] = useState<TView>(VIEW.main);
  const [dir, setDir] = useState<'fwd' | 'back' | ''>('');
  const [browseGroupKey, setBrowseGroupKey] = useState<string>('');
  const [browseMemberKey, setBrowseMemberKey] = useState<string>(choiceAgentKey(value));
  const [showOlder, setShowOlder] = useState(false);
  // Vendors of a many-model provider: stars and picks per provider (vendor-groups.ts), and the groups opened by hand.
  const [vendorPrefs, setVendorPrefs] = useState<Record<string, IVendorPrefs>>({});
  const [openVendors, setOpenVendors] = useState<ReadonlySet<string>>(() => new Set());
  const prefsOf = (provider: string) => vendorPrefs[provider] ?? readVendorPrefs(provider);
  const savePrefs = (provider: string, next: IVendorPrefs) => {
    writeVendorPrefs(provider, next);
    setVendorPrefs((all) => ({ ...all, [provider]: next }));
  };
  const prefsPending = useStore(initialPrefsPending);
  const [savedQuick, setSavedQuick] = useState<string[] | null>(() => loadQuickModels());
  useLayoutEffect(() => {
    const onStorage = (e: StorageEvent) => {
      if (e.key === QUICK_MODELS_STORAGE_KEY) setSavedQuick(loadQuickModels());
    };
    window.addEventListener('storage', onStorage);
    return () => window.removeEventListener('storage', onStorage);
  }, []);
  const [drag, setDrag] = useState<{
    key: string;
    from: number;
    to: number;
    dy: number;
    rowH: number;
  } | null>(null);
  const [eslDown, setEslDown] = useState(false);
  const [thumbDir, setThumbDir] = useState<{ effort: number; mode: number; run: number }>({
    effort: 1,
    mode: 1,
    run: 1,
  });
  const [landed, setLanded] = useState<string | null>(null);
  const [pendingSwitch, setPendingSwitch] = useState<{
    target: IPickerAgent;
    model: AgentModel;
    fromView: TView;
    here: boolean;
    effort: Effort | null;
  } | null>(null);
  const [carryMode, setCarryMode] = useState<TQuickHandoffMode>('note');
  const [switchBusy, setSwitchBusy] = useState(false);
  const [switchErr, setSwitchErr] = useState<string | null>(null);
  const dragRef = useRef<{ key: string; y0: number; from: number; n: number; h: number } | null>(null);

  const { mounted, state } = usePresentFlag(open, EXIT_MS);
  const anchorRef = useRef<HTMLDivElement>(null);
  const [pill, setPill] = useState<HTMLButtonElement | null>(null);
  const popRef = useRef<HTMLDivElement>(null);
  const sliderRef = useRef<HTMLDivElement>(null);

  const agent = agents.find((a) => agentKey(a) === choiceAgentKey(value)) ?? agents[0];
  const listed = useMemo(() => {
    const result = [...agents];
    for (const a of [...(inPlace?.agents ?? []), ...(handoff?.agents ?? [])]) {
      if (!result.some((own) => agentKey(own) === agentKey(a))) result.push(a);
    }
    return result;
  }, [agents, inPlace, handoff]);
  const groups = useMemo(() => pickerGroups(listed, agentKey, extra ? EXTRA_KEY : null), [listed, extra]);
  const currentGroup = groupOfKey(groups, choiceAgentKey(value));
  const activeGroup: IPickerGroup | undefined =
    groups.find((g) => g.key === browseGroupKey) ?? currentGroup ?? groups[0];

  const model = modelOf(agent, value.model);
  const effort = value.effort;
  const levels = stopsOf(model);
  const advanced: Effort[] = levels.filter(
    (e) => agent.provider === 'codex' && (e === 'ultra' || e === 'persistent'),
  );
  const stops = levels.filter((e) => !advanced.includes(e));
  const advancedOn = effort !== null && advanced.includes(effort);
  const standard = stops.find((e) => e === model?.defaultEffort) ?? stops[0];
  const codexModes = [...(standard ? [null] : []), ...advanced];
  const step = effort ? stops.indexOf(effort) : -1;
  const frozen = !!blocked || !!busy;

  const ultracodeOffered = offersUltracode && model?.ultracode === true;
  const ultracode = ultracodeOffered && value.ultracode;
  const asked =
    ultracodeOffered && ultracodeAsked !== null && ultracodeAsked !== ultracode ? ultracodeAsked : null;
  const switchOn = asked ?? ultracode;
  const ultraHint =
    asked === null ? t('next.picker.ultracodeTitle') : t(ULTRACODE_WAITS[asked ? 'on' : 'off']);

  const fastOffered = model?.fast === true;
  const fast = fastOffered && value.fast === true;
  const fastWaits = fastOffered && fastAsked !== null && fastAsked !== fast ? fastAsked : null;
  const fastHint = fastWaits === null ? t('next.picker.fastHint') : t(FAST_WAITS[fastWaits ? 'on' : 'off']);

  const sessionPermission = value.permission ?? runsIn;
  const permission = sessionPermission ?? agent.defaultPermission ?? 'bypass';
  const permissionWaits = permissionAsked !== null && permissionAsked !== permission ? permissionAsked : null;
  const permissionShown = permissionWaits ?? permission;
  const permissionHint = t('next.picker.permissionWaits');
  const permissionScope = t(
    locked && sessionPermission != null
      ? 'next.picker.permissionScope.session'
      : value.permission
        ? 'next.picker.permissionScope.chat'
        : 'next.picker.permissionScope.machine',
    { mode: t(`next.picker.permission.${permission}`) },
  );

  const base = waitingChoice(effortAsked === undefined ? value : { ...value, effort: effortAsked }, {
    ultracodeAsked,
    fastAsked,
    permissionAsked,
  });

  const along = (i: number) => String(stops.length > 1 ? i / (stops.length - 1) : 0);
  useLayoutEffect(() => {
    const slider = sliderRef.current;
    if (!slider || step < 0) return;
    slider.style.setProperty('--p', along(step));
  });

  const navigate = (next: TView) => {
    setDir(VIEW_ORDER[next] >= VIEW_ORDER[view] ? 'fwd' : 'back');
    setView(next);
  };

  const close = () => setOpen(false);
  useOnePopover(open, close);
  const toggle = () => {
    if (switchBusy) return;
    if (open) {
      close();
      return;
    }
    setDir('');
    setView(VIEW.main);
    setShowOlder(false);
    setPendingSwitch(null);
    setSwitchBusy(false);
    setSwitchErr(null);
    setBrowseMemberKey(choiceAgentKey(value));
    setBrowseGroupKey(currentGroup?.key ?? groups[0]?.key ?? '');
    setOpen(true);
  };

  const setStep = (i: number) => {
    if (frozen || stops.length === 0) return;
    const clamped = Math.max(0, Math.min(stops.length - 1, i));
    const next = stops[clamped];
    if (next !== effort) {
      if (step >= 0 && clamped !== step) {
        setThumbDir((d) => ({ ...d, effort: clamped > step ? 1 : -1 }));
      }
      onChange({ ...base, effort: next });
    }
  };

  // Outside press, Esc, and arrow keys on main screen
  useEffect(() => {
    if (!open) return;
    const onDown = (event: PointerEvent) => {
      if (!anchorRef.current?.contains(event.target as Node)) close();
    };
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') close();
      if (!advancedOn && view === VIEW.main && (event.key === 'ArrowRight' || event.key === 'ArrowLeft')) {
        setStep(step + (event.key === 'ArrowRight' ? 1 : -1));
      }
    };
    window.addEventListener('pointerdown', onDown);
    window.addEventListener('keydown', onKey);
    return () => {
      window.removeEventListener('pointerdown', onDown);
      window.removeEventListener('keydown', onKey);
    };
  });

  // Popover position & height fit within visible viewport bounds horizontally and vertically
  const placePopover = () => {
    const pop = popRef.current;
    if (!pop) return;
    const pane = pop.querySelector<HTMLElement>('.hx-picker__pane[data-active="true"]');
    if (!pane) return;
    const anchor = anchorRef.current?.getBoundingClientRect();
    if (anchor) {
      const hBounds = horizontalBounds(anchorRef.current);
      const availW = Math.max(0, hBounds.right - hBounds.left - 2 * POP_EDGE);
      if (availW > 0) {
        pop.style.setProperty('--hx-picker-max-w', `${availW}px`);
      }
      const popW = pop.offsetWidth || Math.min(POP_WIDTH, availW || POP_WIDTH);
      const offsetLeft = clampPopoverLeft(anchor.left, popW, hBounds.left, hBounds.right);
      pop.style.setProperty('--hx-picker-left', `${offsetLeft}px`);
      const originX = Math.max(12, Math.min(popW - 12, 16 - offsetLeft));
      pop.style.setProperty('--hx-picker-origin-x', `${originX}px`);
    }
    let height = pane.scrollHeight;
    if (anchor) {
      const bounds = visibleBounds(anchorRef.current);
      const above = anchor.top - bounds.top - POP_GAP - POP_EDGE;
      const below = bounds.bottom - anchor.bottom - POP_GAP - POP_EDGE;
      const under = height > above && below > above;
      pop.dataset.side = under ? 'below' : 'above';
      const room = Math.max(POP_MIN, under ? below : above);
      pop.style.setProperty('--hx-picker-max', `${room}px`);
      height = Math.min(height, room);
    }
    pop.style.height = `${height}px`;
  };

  useLayoutEffect(placePopover);

  useEffect(() => {
    if (!open) return;
    window.addEventListener('resize', placePopover);
    const vv = window.visualViewport;
    vv?.addEventListener('resize', placePopover);
    return () => {
      window.removeEventListener('resize', placePopover);
      vv?.removeEventListener('resize', placePopover);
    };
  });

  const stepAt = (x: number) => {
    const slider = sliderRef.current;
    if (!slider || stops.length < 2) return;
    const box = slider.getBoundingClientRect();
    const idx = Math.max(
      0,
      Math.min(stops.length - 1, Math.floor(((x - box.left) / box.width) * stops.length)),
    );
    setStep(idx);
  };
  const onSliderDown = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (frozen) return;
    event.currentTarget.setPointerCapture(event.pointerId);
    setEslDown(true);
    stepAt(event.clientX);
  };
  const onSliderMove = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (event.currentTarget.hasPointerCapture(event.pointerId)) stepAt(event.clientX);
  };
  const onSliderUp = () => setEslDown(false);

  const crosses = (target: IPickerAgent) => locked && agentKey(target) !== choiceAgentKey(value);
  const offersHere = (target: IPickerAgent) =>
    !!inPlace?.agents.some(
      (a) => a.provider === target.provider && a.profile === target.profile && a.available && a.canSwitch,
    );
  const pick = (target: IPickerAgent, next: AgentModel, add = false) => {
    if (crosses(target)) {
      const here = offersHere(target);
      if (here || handoff?.onQuickHandoff) {
        setPendingSwitch({
          target,
          model: next,
          fromView: view,
          here,
          effort: withModel(value, target, next).effort,
        });
        setCarryMode(limitOut ? 'history' : 'note');
        setSwitchErr(null);
        navigate(VIEW.switch);
        return;
      }
      close();
      handoff?.onPick(target, next);
      return;
    }
    if (frozen) return;
    if (target.profile) {
      const vendor = vendorOf(next).key;
      if (vendor) savePrefs(target.profile, countUse(prefsOf(target.profile), vendor));
    }
    if (add && multi) {
      multi.onToggle(withModel(base, target, next));
      return;
    }
    onChange(withModel(base, target, next));
    setShowOlder(false);
    navigate(VIEW.main);
  };

  const applyHere = async () => {
    if (!pendingSwitch?.here || switchBusy || busy || !inPlace || inPlace.disabled) return;
    setSwitchBusy(true);
    setSwitchErr(null);
    try {
      await inPlace.onConfirm(pendingSwitch.target, pendingSwitch.model.id, pendingSwitch.effort);
      close();
    } catch (failure) {
      setSwitchErr(failure instanceof Error ? failure.message : t('next.picker.failed'));
    } finally {
      setSwitchBusy(false);
    }
  };

  const confirmSwitch = async () => {
    if (!pendingSwitch || pendingSwitch.here || !handoff?.onQuickHandoff || switchBusy) return;
    const mode: TQuickHandoffMode = carryMode === 'note' && limitOut ? 'history' : carryMode;
    setSwitchBusy(true);
    setSwitchErr(null);
    try {
      await handoff.onQuickHandoff(pendingSwitch.target, pendingSwitch.model, mode);
      close();
    } catch (failure) {
      setSwitchErr(failure instanceof Error ? failure.message : t('next.newChat.failed'));
    } finally {
      setSwitchBusy(false);
    }
  };

  const chosenKeys = new Set((multi?.chosen ?? []).map(choiceKey));
  const isChosen = (target: IPickerAgent, m: AgentModel) =>
    multi
      ? chosenKeys.has(choiceKey({ provider: target.provider, profile: target.profile, model: m.id }))
      : agentKey(target) === choiceAgentKey(value) && m.id === value.model;
  const more = multi ? multi.chosen.length - 1 : 0;
  const startsOn = machine?.choices.find((c) => c.id === machine.current) ?? null;

  const name = [
    modelName(agent, value.model),
    agent.profile && (locked || /^(gpt-)?cx-/.test(agent.profile)) ? agent.name : null,
  ]
    .filter(Boolean)
    .join(' · ');
  useGlide(pill, [name, effort ?? '', more, agentMark(agent), ultracode, fast].join('|'), 'width');

  const nowSec = useNow() / 1000;
  const limitWindows = limits?.state === 'ready' ? windowsOf(limits.limits, nowSec) : [];
  const hasLimits = limitWindows.length > 0;
  const limitOut = limitWindows.some((w) => leftOf(w.window) <= 0);
  const limitResetStr = (() => {
    const outWin = limitWindows.find((w) => leftOf(w.window) <= 0);
    return outWin && !outWin.window.resetUnknown ? formatReset(outWin.window.resetsAt, nowSec) : '';
  })();
  const limitsTip = limitWindows.map((w) => `${windowName(w.kind)} ${leftOf(w.window)}%`).join(' · ');
  const limitWarn = limitWindows.some((w) => leftOf(w.window) <= 10);
  const activeAccount = accounts?.active ?? null;
  const activeAccountLabel = activeAccount
    ? [activeAccount.name, activeAccount.plan].filter(Boolean).join(' ')
    : undefined;
  const showAccountRow = !!(accounts && accounts.list.length > (openAIMode(agent) ? 1 : 0) && activeAccount);
  const showVmRow = !showAccountRow && !!(machine && startsOn);
  const canOpenVmPane = showAccountRow || !!machine;

  const hint = (): string => {
    if (blocked) return blocked;
    if (!model || model.effortUnknown) return t('next.picker.effortNotReported');
    if (stops.length === 0) return t('next.picker.effortNone');
    if (effort) return effortHint(effort);
    if (model.defaultEffort && stops.includes(model.defaultEffort))
      return t('next.picker.effortProviderDefault', { level: effortLabel(model.defaultEffort) });
    return t('next.picker.effortUnknownHint');
  };

  // Quick-access model list
  const currentQuickKey = value.model ? quickModelKey(agent, value.model) : null;
  const singleAgentOnly = locked && !handoff && listed.length <= 1;
  const quickEntries = useMemo(() => {
    if (singleAgentOnly) {
      return agent.available
        ? agent.models.map((m) => ({ key: quickModelKey(agent, m.id), agent, model: m }))
        : [];
    }
    return prefsPending ? [] : resolveQuickEntries(listed, savedQuick, currentQuickKey);
  }, [singleAgentOnly, agent, listed, savedQuick, currentQuickKey, prefsPending]);

  const quickKeySet = useMemo(() => new Set(quickEntries.map((e) => e.key)), [quickEntries]);
  const addableEntries = useMemo(() => {
    const out: { key: string; agent: IPickerAgent; model: AgentModel }[] = [];
    for (const a of listed) {
      if (!a.available) continue;
      for (const m of a.models) {
        const k = quickModelKey(a, m.id);
        if (!quickKeySet.has(k)) out.push({ key: k, agent: a, model: m });
      }
    }
    return out;
  }, [listed, quickKeySet]);

  const updateQuick = (nextKeys: string[], markLanded?: string) => {
    setSavedQuick(nextKeys);
    saveQuickModels(nextKeys);
    if (markLanded) setLanded(markLanded);
  };

  // Pointer drag-and-drop for Quick Access edit list
  useEffect(() => {
    if (!open || view !== VIEW.edit) return;
    const onMove = (e: PointerEvent) => {
      const d = dragRef.current;
      if (!d) return;
      const dy = e.clientY - d.y0;
      const to = Math.max(0, Math.min(d.n - 1, d.from + Math.round(dy / d.h)));
      setDrag({ key: d.key, from: d.from, to, dy, rowH: d.h });
    };
    const onUp = () => {
      const d = dragRef.current;
      if (!d) return;
      dragRef.current = null;
      setDrag((cur) => {
        if (cur && cur.to !== cur.from) {
          const keys = quickEntries.map((e) => e.key);
          const next = keys.filter((x) => x !== d.key);
          next.splice(cur.to, 0, d.key);
          updateQuick(next, d.key);
        }
        return null;
      });
    };
    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
    return () => {
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onUp);
    };
  }, [open, view, quickEntries]);

  const startDrag = (e: ReactPointerEvent<HTMLDivElement>, key: string, index: number) => {
    if ((e.target as HTMLElement).closest('.hx-pk__rb')) return;
    const h = e.currentTarget.offsetHeight || 38;
    dragRef.current = { key, y0: e.clientY, from: index, n: quickEntries.length, h };
    setLanded(null);
    setDrag({ key, from: index, to: index, dy: 0, rowH: h });
    e.preventDefault();
  };

  const openAIGroup = currentGroup?.key === OPENAI && currentGroup.members.length > 1 ? currentGroup : null;
  const switchOpenAIFormat = (memberKey: string) => {
    if (memberKey === EXTRA_KEY) {
      if (extra) {
        setBrowseGroupKey(openAIGroup?.key ?? '');
        setBrowseMemberKey(EXTRA_KEY);
        navigate(VIEW.prov);
      }
      return;
    }
    const target = listed.find((a) => agentKey(a) === memberKey);
    if (!target || !target.available || target.models.length === 0) {
      setBrowseGroupKey(openAIGroup?.key ?? '');
      setBrowseMemberKey(memberKey);
      navigate(VIEW.prov);
      return;
    }
    const sameModel = target.models.find((m) => m.id === value.model) ?? target.models[0];
    onChange(withModel(base, target, sameModel));
  };

  const openProviderGroup = (g: IPickerGroup, memberKey?: string) => {
    setBrowseGroupKey(g.key);
    setBrowseMemberKey(memberKey ?? (g === currentGroup ? choiceAgentKey(value) : g.members[0]?.key) ?? '');
    setShowOlder(false);
    navigate(VIEW.prov);
  };

  // Resolve the active member on the Provider screen
  const activeMemberKey = activeGroup?.members.some((m) => m.key === browseMemberKey)
    ? browseMemberKey
    : (activeGroup?.members[0]?.key ?? '');
  const activeAgent =
    activeMemberKey === EXTRA_KEY ? null : (listed.find((a) => agentKey(a) === activeMemberKey) ?? null);
  const activeOperations =
    onMediaPick && activeAgent?.profile
      ? (media ?? []).filter((row) => row.profileId === activeAgent.profile)
      : [];
  const visibleProvModels = activeAgent
    ? activeAgent.models.filter((m) => !activeOperations.some((row) => row.chatModel === m.id))
    : [];
  const { primary: primaryProvModels, older: olderProvModels } = splitProviderModels(
    visibleProvModels,
    activeAgent && agentKey(activeAgent) === choiceAgentKey(value) ? value.model : null,
  );
  const shownProvModels = showOlder ? [...primaryProvModels, ...olderProvModels] : primaryProvModels;
  const provVendorKey = activeAgent?.profile ?? null;
  const provVendors = provVendorKey ? vendorGroups(visibleProvModels, prefsOf(provVendorKey)) : null;
  const chosenHere = activeAgent && agentKey(activeAgent) === choiceAgentKey(value) ? value.model : null;
  const vendorOpen = (g: { key: string; starred: boolean; uses: number; models: readonly AgentModel[] }) =>
    openVendors.has(`${provVendorKey}:${g.key}`) !==
    (g.starred || g.uses > 0 || g.models.some((m) => m.id === chosenHere));
  const showAllModelsRow = !singleAgentOnly && (groups.length > 1 || addableEntries.length > 0 || !!extra);

  const windowsForTarget = (target: IPickerAgent, modelId = value.model) => {
    if (target.provider === 'antigravity' && allLimits) {
      const pool = modelLimits(allLimits.antigravity, target.provider, modelId);
      const windows = windowsOf(pool, nowSec);
      return windows.length
        ? { windows, updatedAt: toEpochSec(pool?.updatedAt), accountLabel: pool?.plan ?? undefined }
        : null;
    }
    if (target.provider === 'antigravity' && modelId !== value.model) return null;
    if (agentKey(target) === choiceAgentKey(value) && limitWindows.length > 0) {
      return {
        windows: limitWindows,
        updatedAt: limits?.state === 'ready' ? toEpochSec(limits.limits?.updatedAt) : undefined,
        accountLabel: activeAccountLabel,
      };
    }
    const owner = limitsOwnerOf({ provider: target.provider, profile: target.profile ?? null });
    if (allLimits && owner) {
      const provLim = limitsOfOwner(allLimits, owner);
      if (provLim) {
        const wins = windowsOf(provLim, nowSec);
        if (wins.length > 0) {
          return {
            windows: wins,
            updatedAt: toEpochSec(provLim.updatedAt),
            accountLabel: provLim.plan ?? undefined,
          };
        }
      }
    }
    if (limits?.state === 'ready' && limits.others && owner) {
      const match = limits.others.find((o) =>
        owner.profile === null
          ? o.provider === owner.provider && o.name === null
          : o.key === owner.profile || (!owner.profile?.startsWith('cx-') && o.name === target.short),
      );
      if (match) {
        const wins = windowsOf(match.limits, nowSec);
        if (wins.length > 0) {
          return {
            windows: wins,
            updatedAt: toEpochSec(match.limits.updatedAt),
            accountLabel: match.limits.plan ?? undefined,
          };
        }
      }
    }
    return null;
  };

  const loginName = (target: IPickerAgent) =>
    target.profile && target.profile !== 'gpt' ? target.name : t('next.picker.defaultLogin');
  const renderOpenAI = (group: IPickerGroup, selected: string, browsing: boolean) => {
    const { account, modes, logins } = openAIChoices(group, selected);
    const activeIdx = modes.findIndex((m) => m.key === selected);
    const choose = (key: string) => {
      if (key === selected) return;
      if (browsing) {
        setBrowseMemberKey(key);
        setShowOlder(false);
        return;
      }
      const target = listed.find((a) => agentKey(a) === key);
      if (locked) {
        const same = target?.models.find((m) => m.id === value.model);
        if (target?.available && same && (offersHere(target) || handoff?.onQuickHandoff)) pick(target, same);
        else openProviderGroup(group, key);
        return;
      }
      switchOpenAIFormat(key);
    };
    return (
      <>
        {logins.size > 1 && (
          <div className="hx-pk__fld">
            <div className="hx-pk__lbl">{t('next.picker.accountTitle', { agent: 'ChatGPT' })}</div>
            <div
              className="hx-pk__logins"
              role="group"
              aria-label={t('next.picker.accountTitle', { agent: 'ChatGPT' })}
            >
              {Array.from(logins, ([id, m]) => {
                const target = listed.find((a) => agentKey(a) === m.key);
                if (!target) return null;
                const lim = windowsForTarget(target);
                return (
                  <button
                    key={id}
                    type="button"
                    className="hx-pk__row"
                    aria-pressed={account === id}
                    onClick={() => choose(m.key)}
                  >
                    <span className="hx-pk__nm" title={loginName(target)}>
                      {loginName(target)}
                    </span>
                    {lim && (
                      <LimitRingChip
                        name={loginName(target)}
                        windows={lim.windows}
                        nowSec={nowSec}
                        updatedAt={lim.updatedAt}
                      />
                    )}
                    {account === id && <Icon name="check" size="sm" />}
                  </button>
                );
              })}
            </div>
          </div>
        )}
        {modes.length > 1 && (
          <div className="hx-pk__fld">
            <div className="hx-pk__lbl">
              <Icon name="app-window" size="sm" />
              <span>{t('next.picker.modeTitle')}</span>
              <InfoHintIcon
                rows={modes.map(({ mode }) => {
                  const key = mode ?? OPENAI_MODE.harnessly;
                  return [t(`next.picker.mode.${key}`), t(`next.picker.modeHelp.${key}`)] as const;
                })}
                text={t('next.picker.modeHelp')}
              />
            </div>
            <div className="hx-pk__seg" role="group" aria-label={t('next.picker.modeTitle')}>
              <div
                className="hx-pk__seg-th"
                style={stretchThumbStyle(activeIdx, modes.length, thumbDir.run)}
              />
              {modes.map((m, i) => {
                const mode = m.mode ?? OPENAI_MODE.harnessly;
                return (
                  <button
                    key={m.key}
                    type="button"
                    className="hx-pk__seg-btn"
                    aria-pressed={m.key === selected}
                    onClick={() => {
                      if (i !== activeIdx) setThumbDir((d) => ({ ...d, run: i > activeIdx ? 1 : -1 }));
                      choose(m.key);
                    }}
                  >
                    {modes.length < 3 && <Icon name={MODE_ICON[mode]} size="sm" />}
                    <span>{t(`next.picker.mode.${mode}`)}</span>
                  </button>
                );
              })}
            </div>
          </div>
        )}
      </>
    );
  };

  const renderModelRow = (
    target: IPickerAgent,
    m: AgentModel,
    idx: number,
    showLogo: boolean,
    short = false,
  ) => {
    const price = priceLine(m);
    const across = crosses(target);
    const selected = isChosen(target, m);
    const waitingMedia = !!target.profile && !!mediaMachine && media === null;
    const disabled = (frozen && !across) || waitingMedia;
    const rowLim = windowsForTarget(target, m.id);
    const rowOut = Boolean(rowLim && rowLim.windows.some((w) => leftOf(w.window) <= 0));
    const accKey = target.profile ?? target.provider;
    const mode = openAIMode(target);
    const rawAccTag =
      showLogo &&
      mode &&
      groups.some(
        (g) =>
          g.key === OPENAI && g.members.some((m) => m.key.startsWith('cx-') || m.key.startsWith('gpt-cx-')),
      )
        ? [loginName(target), t(`next.picker.mode.${mode}`)].join(' · ')
        : showLogo
          ? accounts?.labelByKey[accKey]
          : undefined;
    const accTag = rawAccTag === 'auto' ? t('next.picker.accountAutoShort') : rawAccTag;
    return (
      <div key={`${agentKey(target)}:${m.id}`} className="hx-option-row" data-multi={multi ? '' : undefined}>
        {multi && !across && (
          <button
            type="button"
            role="checkbox"
            className="hx-option__box"
            disabled={frozen || waitingMedia}
            aria-checked={selected}
            aria-label={t('next.picker.multiAdd', { model: m.label })}
            onClick={() => pick(target, m, true)}
          >
            <Icon name="check" size="sm" />
          </button>
        )}
        <button
          type="button"
          role="option"
          className={`hx-pk__row hx-option is-st${selected ? ' is-cur' : ''}${rowOut ? ' is-out' : ''}`}
          style={{ animationDelay: `${idx * 22}ms` }}
          disabled={disabled}
          data-handoff={across || undefined}
          aria-selected={selected}
          onClick={(event) => pick(target, m, event.shiftKey || event.ctrlKey || event.metaKey)}
        >
          {showLogo && (
            <span className="hx-pk__logo">
              <i className="hx-agent" data-agent={agentMark(target)} aria-hidden="true" />
            </span>
          )}
          <span className="hx-pk__nm">
            {short ? shortLabel(m) : m.label}
            {accTag && <span className="hx-pk__acc">{accTag}</span>}
          </span>
          {price && (
            <span className="hx-pk__side hx-pk__price" title={t('next.picker.priceTip')}>
              {price}
            </span>
          )}
          {rowLim && (
            <span className="hx-pk__limw">
              <LimitRingChip
                name={target.short}
                windows={rowLim.windows}
                nowSec={nowSec}
                mini
                accountLabel={rowLim.accountLabel}
                updatedAt={rowLim.updatedAt}
              />
            </span>
          )}
          {across && offersHere(target) && (
            <span title={t('next.picker.applyTitle')} aria-label={t('next.picker.applyTitle')}>
              <Icon name="arrow-right" size="sm" className="hx-pk__nc" />
            </span>
          )}
          {across && !offersHere(target) && (
            <Tooltip
              label={`${t('next.picker.opensNewChat')} · ${t('next.picker.opensNewChatBody', {
                from: agent.short,
                to: target.short,
              })}`}
              content={
                <div className="hx-ltip hx-ltip--compact">
                  <div className="hx-ltip__ttl">{t('next.picker.opensNewChat')}</div>
                  <div className="hx-ltip__nc">
                    {t('next.picker.opensNewChatBody', { from: agent.short, to: target.short })}
                  </div>
                </div>
              }
            >
              <span aria-label={t('next.handoff.pickOption', { agent: target.short })}>
                <Icon name="message-square-plus" size="sm" className="hx-pk__nc" />
              </span>
            </Tooltip>
          )}
          {!across && selected && <Icon name="check" size="sm" className="hx-pk__ck" />}
        </button>
      </div>
    );
  };

  return (
    <div className="hx-picker-anchor" ref={anchorRef}>
      <button
        ref={setPill}
        type="button"
        className="hx-model hx-tipped"
        data-ultracode={ultracode || undefined}
        aria-expanded={open}
        title={locked ? [agent.provider, agent.profile, name].filter(Boolean).join(' · ') : undefined}
        aria-haspopup="dialog"
        aria-busy={busy || undefined}
        onClick={toggle}
      >
        {!open && (
          <span className="hx-tip">
            {limitsTip ? `${t('next.composer.modelTip')} · ${limitsTip}` : t('next.composer.modelTip')}
          </span>
        )}
        <i className="hx-agent" data-agent={agentMark(agent)} aria-hidden="true" />
        {fast && (
          <i
            className="hx-icon hx-model__fast"
            data-i="zap"
            data-size="sm"
            role="img"
            aria-label={t('next.picker.fast')}
          />
        )}
        <span key={name} className="hx-model__name hx-model__swap">
          {name}
        </span>
        {effort && (
          <span key={effort} className="hx-model__effort hx-model__swap">
            {effortLabel(effort)}
          </span>
        )}
        {limitWarn && <span className="hx-model__warn" aria-hidden="true" />}
        {more > 0 && <span className="hx-model__more">{`+${more}`}</span>}
        <Icon name="chevron-up" size="sm" className="hx-model__chev" />
      </button>

      {mounted && (
        <div
          ref={popRef}
          className="hx-picker"
          data-state={state}
          role="dialog"
          aria-label={t('next.composer.modelTip')}
        >
          <div className="hx-picker__panes">
            {/* 1. MAIN SCREEN */}
            {view === VIEW.main && (
              <div
                key="main"
                className="hx-picker__pane"
                data-pane="main"
                data-active="true"
                data-dir={dir || undefined}
              >
                <button
                  type="button"
                  className="hx-picker__center hx-pk__row is-big"
                  onClick={() => navigate(VIEW.models)}
                >
                  <span className="hx-pk__logo">
                    <i className="hx-agent" data-agent={agentMark(agent)} aria-hidden="true" />
                  </span>
                  <span className={`hx-pk__nm${hasLimits ? ' hx-pk__nm--fit' : ''} hx-picker__model`}>
                    <span className="hx-picker__model-text">{modelLine(agent, value.model)}</span>
                  </span>
                  {hasLimits && (
                    <span className="hx-pk__limw">
                      <LimitRingChip
                        name={agent.short}
                        windows={limitWindows}
                        nowSec={nowSec}
                        accountLabel={activeAccountLabel}
                      />
                    </span>
                  )}
                  <Icon name="chevron-right" size="sm" className="hx-pk__chev" />
                </button>

                {openAIGroup && renderOpenAI(openAIGroup, choiceAgentKey(value), false)}

                {advanced.length > 0 && (
                  <div className="hx-pk__fld">
                    <div className="hx-pk__lbl">
                      <span>{t('next.picker.codexMode')}</span>
                      <InfoHintIcon
                        rows={codexModes.map((mode) =>
                          mode
                            ? ([effortLabel(mode), effortHint(mode)] as const)
                            : ([t('next.picker.normalMode'), t('next.picker.normalHint')] as const),
                        )}
                      />
                    </div>
                    <div className="hx-pk__seg" role="group" aria-label={t('next.picker.codexMode')}>
                      <div
                        className="hx-pk__seg-th"
                        style={stretchThumbStyle(
                          Math.max(0, codexModes.indexOf(advancedOn ? effort : null)),
                          codexModes.length,
                          thumbDir.effort,
                        )}
                      />
                      {codexModes.map((mode) => {
                        const current = mode === null ? !advancedOn : mode === effort;
                        return (
                          <button
                            type="button"
                            className="hx-pk__seg-btn"
                            key={mode ?? 'standard'}
                            aria-pressed={current}
                            disabled={frozen}
                            onClick={() => {
                              if (!current) onChange({ ...base, effort: mode ?? standard ?? null });
                            }}
                          >
                            {mode ? effortLabel(mode) : t('next.picker.normalMode')}
                          </button>
                        );
                      })}
                    </div>
                  </div>
                )}
                {/* Effort pill slider (Sinopia board #141) */}
                {!advancedOn && (
                  <div className="hx-pk__fld">
                    <div className="hx-pk__lbl">
                      <Icon name="gauge" size="sm" />
                      <span>{t('next.picker.effortLabel')}</span>
                      <InfoHintIcon
                        rows={[
                          [t('next.picker.lower'), t('next.picker.lowerHint')],
                          [t('next.picker.higher'), t('next.picker.higherHint')],
                        ]}
                      />
                    </div>
                    {stops.length > 1 &&
                      (() => {
                        const n = stops.length;
                        const idx = Math.max(0, step);
                        return (
                          <div
                            ref={sliderRef}
                            className={`hx-esl hx-effort${eslDown ? ' is-down' : ''}`}
                            style={effortThumbStyle(idx, n, thumbDir.effort)}
                            tabIndex={frozen ? -1 : 0}
                            data-n={n}
                            data-p={step < 0 ? undefined : step}
                            data-frozen={frozen || undefined}
                            role="slider"
                            aria-label={t('next.picker.effortLabel')}
                            aria-valuemin={0}
                            aria-valuemax={n - 1}
                            aria-valuenow={step < 0 ? undefined : step}
                            aria-valuetext={effort ? effortLabel(effort) : t('next.picker.effortUnknown')}
                            aria-disabled={frozen || undefined}
                            title={hint()}
                            onPointerDown={onSliderDown}
                            onPointerMove={onSliderMove}
                            onPointerUp={onSliderUp}
                            onPointerCancel={onSliderUp}
                          >
                            <div className="hx-esl__fill" />
                            {stops.map((stop, i) => (
                              <button
                                key={stop}
                                type="button"
                                tabIndex={-1}
                                className={`hx-esl__cell${step >= 0 && i < step ? ' is-in' : ''}`}
                                data-k={i}
                                aria-label={effortLabel(stop)}
                                title={effortLabel(stop)}
                                onClick={(e) => {
                                  e.stopPropagation();
                                  setStep(i);
                                }}
                              />
                            ))}
                            <div className="hx-esl__pill" aria-hidden="true" />
                            <div className="hx-esl__labels" aria-hidden="true">
                              {stops.map((stop, i) => (
                                <span
                                  key={stop}
                                  className={`hx-effort__label${i === step ? ' is-on' : ''}`}
                                  data-chosen={stop === effort || undefined}
                                >
                                  {effortLabel(stop)}
                                </span>
                              ))}
                            </div>
                          </div>
                        );
                      })()}
                    {(blocked || stops.length < 2 || (!effort && model?.defaultEffort)) && (
                      <div className="hx-picker__hint">{hint()}</div>
                    )}
                    {model?.effortUnknown && agent.profile && !blocked && (
                      <div className="hx-picker__hint">{t('next.picker.effortConfigure')}</div>
                    )}
                  </div>
                )}
                {/* Permission mode */}
                <div className="hx-pk__fld hx-perm" data-frozen={frozen || undefined}>
                  <div className="hx-pk__lbl">
                    <Icon name="shield-check" size="sm" />
                    <span>{t('next.picker.permissionLabel')}</span>
                    <InfoHintIcon
                      text={permissionScope}
                      rows={PERMISSION_MODES.map(
                        (mode) =>
                          [
                            t(`next.picker.permission.${mode}`),
                            t(`next.picker.permissionHint.${mode}`),
                          ] as const,
                      )}
                    />
                  </div>
                  <div className="hx-pk__seg" role="radiogroup" aria-label={t('next.picker.permissionLabel')}>
                    <div
                      className="hx-pk__seg-th"
                      style={stretchThumbStyle(
                        Math.max(0, PERMISSION_MODES.indexOf(permissionShown)),
                        PERMISSION_MODES.length,
                        thumbDir.mode,
                      )}
                    />
                    {PERMISSION_MODES.map((mode, modeIdx) => (
                      <button
                        key={mode}
                        type="button"
                        role="radio"
                        className="hx-pk__seg-btn hx-perm__item"
                        aria-checked={mode === permissionShown}
                        data-mode={mode}
                        disabled={frozen}
                        onClick={() => {
                          if (mode !== permissionShown) {
                            const prevIdx = Math.max(0, PERMISSION_MODES.indexOf(permissionShown));
                            setThumbDir((d) => ({ ...d, mode: modeIdx > prevIdx ? 1 : -1 }));
                            onChange({ ...base, permission: mode });
                          }
                        }}
                      >
                        <Icon name={PERMISSION_ICON[mode]} size="sm" />
                        <span>{t(`next.picker.permission.${mode}`)}</span>
                      </button>
                    ))}
                  </div>
                  {permissionWaits !== null && (
                    <div className="hx-perm__hint" data-pending>
                      {permissionHint}
                    </div>
                  )}
                </div>

                {/* Inline switch rows: Fast & Ultracode */}
                {(fastOffered || ultracodeOffered) && (
                  <>
                    <div className="hx-pk__sep" />
                    {fastOffered ? (
                      <button
                        type="button"
                        role="switch"
                        className="hx-pk__row hx-picker__chip"
                        aria-checked={fastWaits ?? fast}
                        aria-label={t('next.picker.fastChip')}
                        data-mode="fast"
                        data-on={fast || undefined}
                        data-pending={fastWaits !== null || undefined}
                        disabled={frozen}
                        onClick={() => onChange({ ...base, fast: !(fastWaits ?? fast) })}
                      >
                        <Icon name="zap" size="sm" className="hx-pk__ic" />
                        <span className="hx-pk__nm2">
                          <span>{t('next.picker.fastChip')}</span>
                          <InfoHintIcon text={fastHint} />
                        </span>
                        <span className="hx-pk__sw" aria-hidden="true" />
                      </button>
                    ) : null}
                    {ultracodeOffered && (
                      <button
                        type="button"
                        role="switch"
                        className={`hx-pk__row hx-picker__chip${switchOn ? ' is-uc' : ''}`}
                        aria-checked={switchOn}
                        aria-label={t('next.picker.ultracode')}
                        data-mode="ultracode"
                        data-on={ultracode || undefined}
                        data-pending={asked !== null || undefined}
                        disabled={frozen}
                        onClick={() => onChange({ ...base, ultracode: !switchOn })}
                      >
                        <Icon name="workflow" size="sm" className="hx-pk__ic" />
                        <span className="hx-pk__nm2">
                          <span>{t('next.picker.ultracode')}</span>
                          <InfoHintIcon text={ultraHint} />
                        </span>
                        <span className="hx-pk__sw" aria-hidden="true" />
                      </button>
                    )}
                  </>
                )}

                {/* Antigravity execution modes: Boost, Workflows, Goal + Advanced submenu for heavy multi-agent modes */}
                {value.provider === 'antigravity' && (
                  <>
                    <div className="hx-pk__sep" />
                    {AGY_MAIN_MODES.map((m: AgyMode) => {
                      const on = value.agyMode === m;
                      return (
                        <button
                          key={m}
                          type="button"
                          role="switch"
                          className={`hx-pk__row hx-picker__chip${on ? ' is-uc' : ''}`}
                          aria-checked={on}
                          aria-label={t(`next.picker.agyMode.${m}`)}
                          data-mode={`agy-${m}`}
                          data-on={on || undefined}
                          disabled={frozen}
                          onClick={() => onChange({ ...base, agyMode: on ? null : m })}
                        >
                          <Icon name={AGY_MODE_ICON[m]} size="sm" className="hx-pk__ic" />
                          <span className="hx-pk__nm2">
                            <span>{t(`next.picker.agyMode.${m}`)}</span>
                            <InfoHintIcon text={t(`next.picker.agyModeHint.${m}`)} />
                          </span>
                          <span className="hx-pk__sw" aria-hidden="true" />
                        </button>
                      );
                    })}
                    <button
                      type="button"
                      className="hx-pk__row hx-picker__vm"
                      disabled={frozen}
                      onClick={() => navigate(VIEW.agyAdvanced)}
                    >
                      <Icon name="sliders-horizontal" size="sm" className="hx-pk__ic" />
                      <span className="hx-pk__nm2">
                        <span>{t('next.picker.agyAdvanced')}</span>
                        <InfoHintIcon text={t('next.picker.agyAdvancedHint')} />
                      </span>
                      {value.agyMode && (AGY_ADVANCED_MODES as readonly string[]).includes(value.agyMode) && (
                        <span className="hx-pk__side">{t(`next.picker.agyMode.${value.agyMode}`)}</span>
                      )}
                      <Icon name="chevron-right" size="sm" className="hx-pk__chev" />
                    </button>
                  </>
                )}

                {(extra || showAccountRow || showVmRow) && <div className="hx-pk__sep" />}

                {extra && !openAIGroup && (
                  <button
                    type="button"
                    className="hx-pk__row hx-picker__vm"
                    onClick={() => {
                      const g = groups.find((gr) => gr.members.some((m) => m.key === EXTRA_KEY));
                      if (g) openProviderGroup(g, EXTRA_KEY);
                    }}
                  >
                    <span className="hx-pk__logo">
                      <i className="hx-agent" data-agent="codex" aria-hidden="true" />
                    </span>
                    <span className="hx-pk__nm" title={extra.sub}>
                      {extra.label}
                    </span>
                    <Icon name="chevron-right" size="sm" className="hx-pk__chev" />
                  </button>
                )}

                {showAccountRow && activeAccount && (
                  <button
                    type="button"
                    className="hx-pk__row hx-picker__vm"
                    onClick={() => navigate(VIEW.vm)}
                  >
                    <Icon name={accounts.isAuto ? 'sparkles' : 'user'} size="sm" className="hx-pk__ic" />
                    <span className="hx-pk__nm">
                      {[
                        accounts.isAuto ? t('next.picker.accountAuto') : null,
                        activeAccount.name,
                        activeAccount.plan,
                      ]
                        .filter(Boolean)
                        .join(' · ')}
                    </span>
                    {activeAccount.machineName && activeAccount.machineName !== activeAccount.name && (
                      <span className="hx-pk__side">{activeAccount.machineName}</span>
                    )}
                    <Icon name="chevron-right" size="sm" className="hx-pk__chev" />
                  </button>
                )}

                {showVmRow && startsOn && (
                  <button
                    type="button"
                    className="hx-pk__row hx-picker__vm"
                    onClick={() => navigate(VIEW.vm)}
                  >
                    <Icon name="server" size="sm" className="hx-pk__ic" />
                    <span className="hx-pk__nm">{startsOn.name}</span>
                    <Icon name="chevron-right" size="sm" className="hx-pk__chev" />
                  </button>
                )}
              </div>
            )}

            {/* 2. MODELS (QUICK ACCESS) SCREEN */}
            {view === VIEW.models && (
              <div
                key="models"
                className="hx-picker__pane"
                data-pane="models"
                data-active="true"
                data-dir={dir || undefined}
              >
                <div className="hx-pk__hd">
                  <button
                    type="button"
                    className="hx-pk__back"
                    aria-label={t('next.picker.back')}
                    onClick={() => navigate(VIEW.main)}
                  >
                    <Icon name="chevron-left" size="sm" />
                  </button>
                  <span>{t('next.picker.modelTitle')}</span>
                  {!singleAgentOnly && !prefsPending && (
                    <button
                      type="button"
                      className="hx-pk__back hx-pk__hd-end"
                      title={t('next.picker.quickAccessEdit')}
                      aria-label={t('next.picker.quickAccessEdit')}
                      onClick={() => navigate(VIEW.edit)}
                    >
                      <Icon name="settings-2" size="sm" />
                    </button>
                  )}
                </div>

                {!singleAgentOnly && prefsPending && (
                  <div className="hx-picker__hint" role="status">
                    {t('next.settings.loading')}
                  </div>
                )}
                <div role="listbox" aria-label={t('next.picker.modelTitle')}>
                  {quickEntries.map((entry, idx) =>
                    renderModelRow(entry.agent, entry.model, idx, !singleAgentOnly),
                  )}
                </div>

                {showAllModelsRow && (
                  <>
                    <div className="hx-pk__sep" />
                    <button type="button" className="hx-pk__row" onClick={() => navigate(VIEW.all)}>
                      <Icon name="layout-grid" size="sm" className="hx-pk__ic" />
                      <span className="hx-pk__nm">{t('next.picker.allModels')}</span>
                      <span className="hx-pk__side">
                        {t('next.picker.providersCount', { n: groups.length })}
                      </span>
                      <Icon name="chevron-right" size="sm" className="hx-pk__chev" />
                    </button>
                  </>
                )}

                {multi && <div className="hx-picker__hint">{t('next.picker.multiHint')}</div>}
                {blocked && <div className="hx-picker__hint">{blocked}</div>}
              </div>
            )}

            {/* 3. QUICK ACCESS EDIT SCREEN */}
            {view === VIEW.edit && (
              <div
                key="edit"
                className="hx-picker__pane"
                data-pane="edit"
                data-active="true"
                data-dir={dir || undefined}
              >
                <div className="hx-pk__hd">
                  <button
                    type="button"
                    className="hx-pk__back"
                    aria-label={t('next.picker.back')}
                    onClick={() => navigate(VIEW.models)}
                  >
                    <Icon name="chevron-left" size="sm" />
                  </button>
                  <span>{t('next.picker.quickAccess')}</span>
                </div>
                <div className="hx-pk__sub">{t('next.picker.dragToReorder')}</div>

                {quickEntries.map((entry, idx) => {
                  let st: CSSProperties | undefined;
                  if (drag) {
                    if (drag.key === entry.key) {
                      st = { transform: `translateY(${drag.dy}px) scale(1.02)` };
                    } else if (drag.from < drag.to && idx > drag.from && idx <= drag.to) {
                      st = { transform: `translateY(${-drag.rowH}px)` };
                    } else if (drag.to < drag.from && idx >= drag.to && idx < drag.from) {
                      st = { transform: `translateY(${drag.rowH}px)` };
                    }
                  }
                  const isDragging = drag?.key === entry.key;
                  const isLanded = landed === entry.key && !drag;
                  return (
                    <div
                      key={entry.key}
                      data-k={entry.key}
                      className={`hx-pk__row is-er${isDragging ? ' is-drag' : ''}${isLanded ? ' is-landed' : ''}`}
                      style={st}
                      onPointerDown={(e) => startDrag(e, entry.key, idx)}
                    >
                      <button
                        type="button"
                        className="hx-pk__rb hx-pk__rb--rm"
                        title={t('next.picker.quickRemove')}
                        aria-label={t('next.picker.quickRemove')}
                        onClick={(e) => {
                          e.stopPropagation();
                          updateQuick(quickEntries.map((x) => x.key).filter((k) => k !== entry.key));
                        }}
                      >
                        <Icon name="minus" size="sm" />
                      </button>
                      <span className="hx-pk__logo">
                        <i className="hx-agent" data-agent={agentMark(entry.agent)} aria-hidden="true" />
                      </span>
                      <span className="hx-pk__nm">{entry.model.label}</span>
                      <Icon name="menu" size="sm" className="hx-pk__grip" />
                    </div>
                  );
                })}

                {addableEntries.length > 0 && (
                  <>
                    <div className="hx-pk__sep" />
                    <div className="hx-pk__lbl" style={{ margin: '8px 10px 2px' }}>
                      {t('next.picker.quickAdd')}
                    </div>
                    <div className="hx-pk__scrl">
                      {addableEntries.map((entry) => (
                        <button
                          key={entry.key}
                          type="button"
                          className="hx-pk__row is-er"
                          onClick={() =>
                            updateQuick([...quickEntries.map((x) => x.key), entry.key], entry.key)
                          }
                        >
                          <span className="hx-pk__rb hx-pk__rb--add">
                            <Icon name="plus" size="sm" />
                          </span>
                          <span className="hx-pk__logo">
                            <i className="hx-agent" data-agent={agentMark(entry.agent)} aria-hidden="true" />
                          </span>
                          <span className="hx-pk__nm">{entry.model.label}</span>
                        </button>
                      ))}
                    </div>
                  </>
                )}
              </div>
            )}

            {/* 4. ALL MODELS (PROVIDERS) SCREEN */}
            {view === VIEW.all && (
              <div
                key="all"
                className="hx-picker__pane"
                data-pane="all"
                data-active="true"
                data-dir={dir || undefined}
              >
                <div className="hx-pk__hd">
                  <button
                    type="button"
                    className="hx-pk__back"
                    aria-label={t('next.picker.back')}
                    onClick={() => navigate(VIEW.models)}
                  >
                    <Icon name="chevron-left" size="sm" />
                  </button>
                  <span>{t('next.picker.allModels')}</span>
                </div>
                {groups.map((g, idx) => {
                  const mark = g.agent ? agentMark(g.agent) : 'codex';
                  const label = g.agent ? g.agent.short : t('next.picker.openai');
                  return (
                    <button
                      key={g.key}
                      type="button"
                      className="hx-pk__row is-st"
                      style={{ animationDelay: `${idx * 22}ms` }}
                      onClick={() => openProviderGroup(g)}
                    >
                      <span className="hx-pk__logo">
                        <i className="hx-agent" data-agent={mark} aria-hidden="true" />
                      </span>
                      <span className="hx-pk__nm">{label}</span>
                      <Icon name="chevron-right" size="sm" className="hx-pk__chev" />
                    </button>
                  );
                })}
                {onConnectProvider &&
                  (() => {
                    const unconnected = CONNECT_PROVIDERS.filter((p) => !p.connected(groups));
                    return (
                      <>
                        <div className="hx-pk__sep" />
                        <div className="hx-pk__lbl">{t('next.picker.connectSection')}</div>
                        {unconnected.map((p, idx) => (
                          <button
                            key={p.id}
                            type="button"
                            className="hx-pk__row hx-pk__row--connect is-st"
                            style={{ animationDelay: `${(groups.length + idx) * 22}ms` }}
                            onClick={() => {
                              close();
                              onConnectProvider(p.id);
                            }}
                          >
                            <span className="hx-pk__logo">
                              <i className="hx-agent" data-agent={p.mark} aria-hidden="true" />
                            </span>
                            <span className="hx-pk__nm">{p.label}</span>
                            <Icon name="plus" size="sm" className="hx-pk__chev" />
                          </button>
                        ))}
                        <button
                          type="button"
                          className="hx-pk__row hx-pk__row--connect is-st"
                          style={{ animationDelay: `${(groups.length + unconnected.length) * 22}ms` }}
                          onClick={() => {
                            close();
                            onConnectProvider('other');
                          }}
                        >
                          <span className="hx-pk__logo">
                            <Icon name="plus" size="sm" />
                          </span>
                          <span className="hx-pk__nm">{t('next.picker.otherProvider')}</span>
                          <Icon name="chevron-right" size="sm" className="hx-pk__chev" />
                        </button>
                      </>
                    );
                  })()}
              </div>
            )}

            {/* 5. PROVIDER MODELS SCREEN */}
            {view === VIEW.prov && (
              <div
                key={`prov-${activeGroup?.key ?? ''}`}
                className="hx-picker__pane"
                data-pane="prov"
                data-active="true"
                data-dir={dir || undefined}
              >
                <div className="hx-pk__hd">
                  <button
                    type="button"
                    className="hx-pk__back"
                    aria-label={t('next.picker.back')}
                    onClick={() => navigate(VIEW.all)}
                  >
                    <Icon name="chevron-left" size="sm" />
                  </button>
                  <span className="hx-pk__logo">
                    <i
                      className="hx-agent"
                      data-agent={activeGroup?.agent ? agentMark(activeGroup.agent) : 'codex'}
                      aria-hidden="true"
                    />
                  </span>
                  <span>{activeGroup?.agent ? activeGroup.agent.short : t('next.picker.openai')}</span>
                </div>

                {activeGroup?.key === OPENAI &&
                  activeGroup.members.length > 1 &&
                  renderOpenAI(activeGroup, activeMemberKey, true)}

                {activeMemberKey === EXTRA_KEY && extra ? (
                  <div role="listbox">
                    {extra.signIn}
                    {!extra.signIn && extra.models === null && (
                      <div className="hx-options__note">{t('next.picker.chatLoading')}</div>
                    )}
                    {!extra.signIn &&
                      extra.models?.map((m, idx) => (
                        <button
                          key={m.id}
                          type="button"
                          role="option"
                          className="hx-pk__row hx-option is-st"
                          style={{ animationDelay: `${idx * 22}ms` }}
                          aria-selected={false}
                          onClick={() => {
                            setOpen(false);
                            extra.onPick(m.id);
                          }}
                        >
                          <span className="hx-pk__nm">{m.label}</span>
                          <Icon name="arrow-right" size="sm" className="hx-pk__chev" />
                        </button>
                      ))}
                  </div>
                ) : (
                  activeAgent && (
                    <div role="listbox">
                      {!activeAgent.available && (
                        <div className="hx-options__note">{unavailableNote(activeAgent)}</div>
                      )}
                      {!activeAgent.available && openAIMode(activeAgent) && extra?.signIn}
                      {activeAgent.available &&
                        provVendors &&
                        provVendorKey &&
                        provVendors.map((g) => {
                          const isOpen = vendorOpen(g);
                          const toggleKey = `${provVendorKey}:${g.key}`;
                          return (
                            <div key={g.key || '-'} className="hx-pk__vendor" data-open={isOpen || undefined}>
                              <div className="hx-pk__vhd">
                                <button
                                  type="button"
                                  className="hx-pk__vname"
                                  aria-expanded={isOpen}
                                  onClick={() =>
                                    setOpenVendors((s) => {
                                      const next = new Set(s);
                                      if (next.has(toggleKey)) next.delete(toggleKey);
                                      else next.add(toggleKey);
                                      return next;
                                    })
                                  }
                                >
                                  <Icon name={isOpen ? 'chevron-down' : 'chevron-right'} size="sm" />
                                  <span>{g.name || t('next.picker.vendorOther')}</span>
                                  <span className="hx-pk__vn">{g.models.length}</span>
                                </button>
                                {g.key && (
                                  <button
                                    type="button"
                                    className="hx-pk__star"
                                    aria-pressed={g.starred}
                                    aria-label={t(
                                      g.starred ? 'next.picker.vendorUnstar' : 'next.picker.vendorStar',
                                      {
                                        vendor: g.name,
                                      },
                                    )}
                                    onClick={() =>
                                      savePrefs(provVendorKey, toggleStar(prefsOf(provVendorKey), g.key))
                                    }
                                  >
                                    <Icon name="star" size="sm" />
                                  </button>
                                )}
                              </div>
                              {isOpen &&
                                g.models.map((m, idx) => renderModelRow(activeAgent, m, idx, false, true))}
                            </div>
                          );
                        })}
                      {activeAgent.available &&
                        !provVendors &&
                        shownProvModels.map((m, idx) => renderModelRow(activeAgent, m, idx, false))}
                      {activeAgent.available && !provVendors && olderProvModels.length > 0 && (
                        <button
                          type="button"
                          className={`hx-pk__more${showOlder ? ' is-open' : ''}`}
                          onClick={() => setShowOlder((v) => !v)}
                        >
                          <Icon name="chevron-down" size="sm" />
                          <span>
                            {showOlder
                              ? t('next.picker.hideOlder')
                              : t('next.picker.olderVersions', { n: olderProvModels.length })}
                          </span>
                        </button>
                      )}
                      {activeOperations.map((row) => (
                        <button
                          key={`${row.model}:${row.operation}`}
                          type="button"
                          className="hx-pk__row hx-option"
                          role="option"
                          aria-selected={false}
                          disabled={!!busy || !!row.unavailable}
                          onClick={() => {
                            close();
                            onMediaPick?.(row);
                          }}
                        >
                          <span className="hx-pk__nm">{row.model}</span>
                          <span className="hx-pk__side">
                            {t(`next.providerMedia.${row.unavailable || row.operation}`)}
                          </span>
                        </button>
                      ))}
                      {catalogNote(activeAgent) && (
                        <div className="hx-picker__hint">{catalogNote(activeAgent)}</div>
                      )}
                    </div>
                  )
                )}
                {multi && <div className="hx-picker__hint">{t('next.picker.multiHint')}</div>}
                {blocked && <div className="hx-picker__hint">{blocked}</div>}
              </div>
            )}

            {/* 6a. ANTIGRAVITY ADVANCED MODES SCREEN */}
            {value.provider === 'antigravity' && view === VIEW.agyAdvanced && (
              <div
                key="agyAdvanced"
                className="hx-picker__pane"
                data-pane="agyAdvanced"
                data-active="true"
                data-dir={dir || undefined}
              >
                <div className="hx-pk__hd">
                  <button
                    type="button"
                    className="hx-pk__back"
                    aria-label={t('next.picker.back')}
                    onClick={() => navigate(VIEW.main)}
                  >
                    <Icon name="chevron-left" size="sm" />
                  </button>
                  <span>{t('next.picker.agyAdvanced')}</span>
                </div>
                {AGY_ADVANCED_MODES.map((m: AgyMode) => {
                  const on = value.agyMode === m;
                  return (
                    <button
                      key={m}
                      type="button"
                      role="switch"
                      className={`hx-pk__row hx-picker__chip${on ? ' is-uc' : ''}`}
                      aria-checked={on}
                      aria-label={t(`next.picker.agyMode.${m}`)}
                      data-mode={`agy-${m}`}
                      data-on={on || undefined}
                      disabled={frozen}
                      onClick={() => onChange({ ...base, agyMode: on ? null : m })}
                    >
                      <Icon name={AGY_MODE_ICON[m]} size="sm" className="hx-pk__ic" />
                      <span className="hx-pk__nm2">
                        <span>{t(`next.picker.agyMode.${m}`)}</span>
                        <InfoHintIcon text={t(`next.picker.agyModeHint.${m}`)} />
                      </span>
                      <span className="hx-pk__sw" aria-hidden="true" />
                    </button>
                  );
                })}
              </div>
            )}

            {/* 6. ACCOUNT / VM PICKER SCREEN */}
            {canOpenVmPane && view === VIEW.vm && (
              <div
                key="vm"
                className="hx-picker__pane"
                data-pane="vm"
                data-active="true"
                data-dir={dir || undefined}
              >
                <div className="hx-pk__hd">
                  <button
                    type="button"
                    className="hx-pk__back"
                    aria-label={t('next.picker.back')}
                    onClick={() => navigate(VIEW.main)}
                  >
                    <Icon name="chevron-left" size="sm" />
                  </button>
                  <span>
                    {showAccountRow
                      ? t('next.picker.accountTitle', { agent: agent.short })
                      : t('next.picker.whereAgentWorks')}
                  </span>
                </div>
                {showAccountRow && accounts ? (
                  <div role="listbox" aria-label={t('next.picker.accountTitle', { agent: agent.short })}>
                    <button
                      type="button"
                      role="option"
                      className={`hx-pk__row hx-option is-st${accounts.isAuto ? ' is-cur' : ''}`}
                      aria-selected={accounts.isAuto}
                      onClick={() => {
                        accounts.onPick('auto');
                        navigate(VIEW.main);
                      }}
                    >
                      <Icon name="sparkles" size="sm" className="hx-pk__ic" />
                      <span className="hx-pk__nm">
                        {t('next.picker.accountAuto')}
                        <span className="hx-pk__acc">{t('next.picker.accountAutoHint')}</span>
                      </span>
                      <span className="hx-pk__ckw">
                        {accounts.isAuto && <Icon name="check" size="sm" className="hx-pk__ck" />}
                      </span>
                    </button>
                    {(() => {
                      const machineOrder: string[] = [];
                      const byMachine = new Map<string, IProviderAccount[]>();
                      for (const acc of accounts.list) {
                        const existing = byMachine.get(acc.machineId);
                        if (existing) existing.push(acc);
                        else {
                          machineOrder.push(acc.machineId);
                          byMachine.set(acc.machineId, [acc]);
                        }
                      }
                      let rowIdx = 1;
                      return machineOrder.map((mid) => {
                        const group = byMachine.get(mid) ?? [];
                        const first = group[0];
                        if (!first) return null;
                        const hdrDelay = `${rowIdx++ * 22}ms`;
                        return (
                          <div key={mid}>
                            <div className="hx-pk__grp" style={{ animationDelay: hdrDelay }}>
                              <span className={`hx-pk__dotst${first.online ? ' is-ok' : ''}`} />
                              <span>{first.machineName}</span>
                            </div>
                            {group.map((acc) => {
                              const selected = !accounts.isAuto && accounts.selectedId === acc.id;
                              const accWins = accountWindowsOf(acc);
                              const accLbl = [acc.name, acc.plan].filter(Boolean).join(' ');
                              const delay = `${rowIdx++ * 22}ms`;
                              return (
                                <button
                                  key={acc.id}
                                  type="button"
                                  role="option"
                                  className={`hx-pk__row hx-option is-st${selected ? ' is-cur' : ''}${acc.online ? '' : ' is-dis'}`}
                                  style={{ animationDelay: delay }}
                                  disabled={!acc.online}
                                  aria-selected={selected}
                                  onClick={() => {
                                    accounts.onPick(acc.id);
                                    navigate(VIEW.main);
                                  }}
                                >
                                  <span className="hx-pk__logo">
                                    <i
                                      className="hx-agent"
                                      data-agent={agentMark(agent)}
                                      aria-hidden="true"
                                    />
                                  </span>
                                  <span className="hx-pk__nm">
                                    {acc.name}
                                    {acc.plan && <span className="hx-pk__acc">{acc.plan}</span>}
                                  </span>
                                  {accWins.length > 0 && (
                                    <span className="hx-pk__limw">
                                      <LimitRingChip
                                        name={agent.short}
                                        windows={accWins}
                                        nowSec={nowSec}
                                        flat
                                        accountLabel={accLbl}
                                      />
                                    </span>
                                  )}
                                  <span className="hx-pk__ckw">
                                    {selected && <Icon name="check" size="sm" className="hx-pk__ck" />}
                                  </span>
                                </button>
                              );
                            })}
                          </div>
                        );
                      });
                    })()}
                  </div>
                ) : (
                  machine && (
                    <>
                      <div role="listbox">
                        {machine.choices.map((c, idx) => {
                          const selected = c.id === machine.current;
                          const isAuto = c.id === 'auto';
                          return (
                            <button
                              key={c.id}
                              type="button"
                              role="option"
                              className={`hx-pk__row hx-option is-st${selected ? ' is-cur' : ''}${c.off ? ' is-dis' : ''}`}
                              style={{ animationDelay: `${idx * 22}ms` }}
                              disabled={c.off}
                              aria-selected={selected}
                              onClick={() => {
                                machine.onPick(c.id);
                                navigate(VIEW.main);
                              }}
                            >
                              {isAuto ? (
                                <Icon name="sparkles" size="sm" className="hx-pk__ic" />
                              ) : (
                                <span className="hx-pk__logo">
                                  <span className={`hx-pk__dotst${c.off ? '' : ' is-ok'}`} />
                                </span>
                              )}
                              <span className="hx-pk__nm">{c.name}</span>
                              {c.note && <span className="hx-pk__side">{c.note}</span>}
                              {selected && <Icon name="check" size="sm" className="hx-pk__ck" />}
                            </button>
                          );
                        })}
                      </div>
                      <div className="hx-pk__foot">
                        <Icon name="info" size="sm" />
                        <span>{t('next.picker.vmOnlyNewChats')}</span>
                      </div>
                    </>
                  )
                )}
              </div>
            )}

            {/* 7. INLINE NEW CHAT HANDOFF SCREEN (Sinopia board #141) */}
            {pendingSwitch && view === VIEW.switch && (
              <div
                key="switch"
                className="hx-picker__pane"
                data-pane="switch"
                data-active="true"
                data-dir={dir || undefined}
              >
                <div className="hx-pk__hd">
                  <button
                    type="button"
                    className="hx-pk__back"
                    aria-label={t('next.picker.back')}
                    disabled={switchBusy}
                    onClick={() => navigate(pendingSwitch.fromView)}
                  >
                    <Icon name="chevron-left" size="sm" />
                  </button>
                  <span>{t(pendingSwitch.here ? 'next.picker.applyTitle' : 'next.picker.switchTitle')}</span>
                </div>
                <div className="hx-pk__swft">
                  <span className="hx-pk__swm">
                    <span className="hx-pk__logo">
                      <i className="hx-agent" data-agent={agentMark(agent)} aria-hidden="true" />
                    </span>
                    <span>{name}</span>
                  </span>
                  <Icon name="arrow-right" size="sm" className="hx-pk__swarr" />
                  <span className="hx-pk__swm">
                    <span className="hx-pk__logo">
                      <i
                        className="hx-agent"
                        data-agent={agentMark(pendingSwitch.target)}
                        aria-hidden="true"
                      />
                    </span>
                    <span>{pendingSwitch.model.label}</span>
                  </span>
                </div>
                {pendingSwitch.here ? (
                  <>
                    <div className="hx-pk__swwhy">
                      {t('next.picker.applyPrivacy', {
                        account: [
                          pendingSwitch.target.provider,
                          pendingSwitch.target.name,
                          pendingSwitch.target.profile ?? t('next.picker.mainAccount'),
                        ].join(' · '),
                      })}
                    </div>
                    <div className="hx-pk__swwhy">
                      {pendingSwitch.model.label}
                      {pendingSwitch.model.efforts.length > 1 ? (
                        <label
                          style={{
                            display: 'flex',
                            alignItems: 'center',
                            justifyContent: 'space-between',
                            marginTop: 8,
                          }}
                        >
                          {t('next.picker.effortLabel')}
                          <select
                            className="hx-pk__btn"
                            disabled={switchBusy}
                            value={pendingSwitch.effort ?? ''}
                            onChange={(event) => {
                              const effort =
                                pendingSwitch.model.efforts.find((level) => level === event.target.value) ??
                                null;
                              setPendingSwitch({ ...pendingSwitch, effort });
                              setSwitchErr(null);
                            }}
                          >
                            {!pendingSwitch.effort && (
                              <option value="">{t('next.picker.effortUnknown')}</option>
                            )}
                            {stopsOf(pendingSwitch.model).map((level) => (
                              <option key={level} value={level}>
                                {effortLabel(level)}
                              </option>
                            ))}
                          </select>
                        </label>
                      ) : (
                        pendingSwitch.effort && ' · ' + effortLabel(pendingSwitch.effort)
                      )}
                    </div>
                    {(!inPlace || inPlace.disabled || !offersHere(pendingSwitch.target)) && (
                      <div role="alert" className="hx-pk__swerr">
                        {t('next.picker.switchUnavailable')}
                      </div>
                    )}
                    <div className="hx-pk__acts" style={{ flexDirection: 'column' }}>
                      <button
                        type="button"
                        className="hx-pk__btn hx-pk__btn--pri"
                        disabled={
                          switchBusy ||
                          busy ||
                          !inPlace ||
                          inPlace.disabled ||
                          !offersHere(pendingSwitch.target)
                        }
                        onClick={() => void applyHere()}
                      >
                        {t(switchBusy ? 'next.picker.applyingHere' : 'next.picker.applyHere')}
                      </button>
                      {handoff && (
                        <button
                          type="button"
                          className="hx-pk__btn"
                          disabled={switchBusy}
                          onClick={() => {
                            setSwitchErr(null);
                            if (handoff.onQuickHandoff) setPendingSwitch({ ...pendingSwitch, here: false });
                            else {
                              close();
                              handoff.onPick(pendingSwitch.target, pendingSwitch.model);
                            }
                          }}
                        >
                          {t('next.picker.applyNew')}
                        </button>
                      )}
                      <button
                        type="button"
                        className="hx-pk__btn"
                        disabled={switchBusy}
                        onClick={() => navigate(pendingSwitch.fromView)}
                      >
                        {t('next.picker.switchCancel')}
                      </button>
                    </div>
                  </>
                ) : (
                  <>
                    <div className="hx-pk__swwhy">
                      {offersHere(pendingSwitch.target)
                        ? t('next.picker.applyCarry')
                        : t('next.picker.switchWhy', {
                            from: agent.short,
                            to: pendingSwitch.target.short,
                            model: pendingSwitch.model.label,
                          })}
                    </div>
                    <div className="hx-pk__lbl" style={{ margin: '10px 8px 6px' }}>
                      {t('next.picker.switchCarryLabel')}
                    </div>
                    <div
                      className="hx-pk__cards"
                      role="radiogroup"
                      aria-label={t('next.picker.switchCarryLabel')}
                    >
                      {(
                        [
                          {
                            id: 'note' as const,
                            title: t('next.picker.switchNoteTitle'),
                            meta: '',
                            desc: t('next.picker.switchNoteDesc', { model: name }),
                            ok: !limitOut,
                            why: limitOut
                              ? limitResetStr
                                ? t('next.picker.switchNoteNoLimitReset', {
                                    agent: agent.short,
                                    reset: limitResetStr,
                                  })
                                : t('next.picker.switchNoteNoLimit', { agent: agent.short })
                              : '',
                          },
                          {
                            id: 'history' as const,
                            title: t('next.picker.switchHistoryTitle'),
                            meta: '',
                            desc: t('next.picker.switchHistoryDesc'),
                            ok: true,
                            why: '',
                          },
                          {
                            id: 'link' as const,
                            title: t('next.picker.switchLinkTitle'),
                            meta: t('next.picker.switchLinkMeta'),
                            desc: t('next.picker.switchLinkDesc'),
                            ok: true,
                            why: '',
                          },
                        ] as const
                      ).map((item, idx) => {
                        const effective = carryMode === 'note' && limitOut ? 'history' : carryMode;
                        const on = effective === item.id && item.ok;
                        return (
                          <button
                            key={item.id}
                            type="button"
                            role="radio"
                            className={`hx-pk__card${on ? ' is-on' : ''}`}
                            style={{ animationDelay: `${idx * 40}ms` }}
                            aria-checked={on}
                            disabled={!item.ok || switchBusy}
                            onClick={() => setCarryMode(item.id)}
                          >
                            <span className="hx-pk__radio" aria-hidden="true" />
                            <span className="hx-pk__card-m">
                              <span className="hx-pk__card-t">
                                <span>{item.title}</span>
                                {item.meta && <span className="hx-pk__card-meta">{item.meta}</span>}
                              </span>
                              <span className="hx-pk__card-d" style={{ display: 'block' }}>
                                {item.desc}
                              </span>
                              {item.why && (
                                <span className="hx-pk__card-why">
                                  <Icon name="triangle-alert" size="sm" />
                                  <span>{item.why}</span>
                                </span>
                              )}
                            </span>
                          </button>
                        );
                      })}
                    </div>
                  </>
                )}
                {switchErr && (
                  <div className="hx-pk__swerr" role="alert">
                    {switchErr}
                  </div>
                )}
                {!pendingSwitch.here && (
                  <div className="hx-pk__acts">
                    <button
                      type="button"
                      className="hx-pk__btn"
                      disabled={switchBusy}
                      onClick={() => navigate(pendingSwitch.fromView)}
                    >
                      {t('next.picker.switchCancel')}
                    </button>
                    <button
                      type="button"
                      className="hx-pk__btn hx-pk__btn--pri"
                      disabled={switchBusy}
                      onClick={() => void confirmSwitch()}
                    >
                      <Icon name="message-square-plus" size="sm" />
                      <span>
                        {switchBusy ? t('next.picker.switchOpening') : t('next.picker.switchConfirm')}
                      </span>
                    </button>
                  </div>
                )}
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  );
};

export default ModelPicker;
