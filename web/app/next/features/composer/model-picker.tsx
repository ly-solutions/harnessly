// The pill over the field and its popover (the design's .hx-model and .hx-picker): the first screen is the depth of
// thinking on a slider of the stops the model takes, a tap on the agent and model goes to the second, the agents in
// segments and their models in a sideways carousel. In a created chat the agent is fixed and only its models show.
// Ultracode (Claude Code's mode of dynamic workflows with subagents) is no stop of the slider: a chip of its own under
// it, on the models that run it, and on the pill a glow and a mark of its own beside «model · depth». The pill and the
// chip's fill are what the agent was last seen running; a turn of the chip the agent has not confirmed yet shows on the
// chip (its switch state and outline) and in its hint, never on the pill. On the phone it stays the same compact popover over the pill (the
// design's mobile.css keeps it one), its rows a finger tall. A new chat of a person with several machines also says
// the machine it starts on, a row under the depth that opens a third screen of the machines: another one
// brings that machine's agents and models, the ones logged in there. Under the depth sit the permission mode, three
// segments (plan, ask, ask nothing), and under them one row of chips: the fast mode on the models that run it
// and ultracode, each a switch whose hint (on hover, above it) says what it does or that an ask waits for the agent;
// both show what the agent was last seen running.
import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from 'react';
import {
  agentKey,
  choiceAgentKey,
  effortHint,
  effortLabel,
  unavailableNote,
  catalogNote,
  modelLine,
  modelName,
  modelOf,
  withModel,
  type IModelChoice,
  type IPickerAgent,
} from '@/next/features/composer/agents';
import { useProviderMedia, type ProviderMedia } from '@/next/features/composer/provider-media';
import { choiceKey } from '@/next/features/composer/multi-model';
import {
  EFFORTS,
  PERMISSION_MODES,
  type AgentModel,
  type MachineId,
  type Effort,
  type PermissionMode,
} from '@/next/protocol/v2';
import Icon from '@/next/ui/icon';
import { useNow } from '@/next/features/limits/limits-chip';
import LimitsBrief from '@/next/features/limits/limits-brief';
import { leftOf, windowShort, windowsOf, type LimitsView } from '@/next/features/limits/model';
import Tooltip from '@/next/ui/tooltip';
import { useOnePopover } from '@/next/ui/one-popover';
import { usePresentFlag } from '@/next/ui/presence';
import { useGlide } from '@/next/ui/use-glide';
import type { IMachineChoice } from '@/next/features/sidebar/types';
import { t } from '@/next/i18n';
import { useCoverField } from '@/next/stores/field-cover';
// The trigger's own look (.hx-model) is the composer's: a picker outside the field brings it along.
import '@/next/styles/composer.css';
import '@/next/styles/picker.css';
import {
  groupOfKey,
  modelHint,
  openAIMode,
  OPENAI_MODE,
  pickerGroups,
  type IPickerGroup,
} from '@/next/features/composer/picker-groups';

/** The popover's gap to the pill and to the window's edge, px, and the least it shrinks to. */
const POP_GAP = 10;
const POP_EDGE = 8;
const POP_MIN = 160;
const EXIT_MS = 240;

/** The part of the window the popover can show in: the window less what an ancestor with its own overflow cuts off (a screen
 *  body under a header clips at its top edge, and a popover that reached past it lost its first rows). */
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

const VIEW = { effort: 'effort', models: 'models', machines: 'machines' } as const;
type TView = (typeof VIEW)[keyof typeof VIEW];

export interface IModelPickerProps {
  value: IModelChoice;
  /** The agents to offer: every ready one for a new chat, the chat's own one in a created chat. */
  agents: readonly IPickerAgent[];
  /** A created chat: the agent stays, only its models and the depth change. */
  locked: boolean;
  /** A change waits for the agent's answer: the pill dims, the choice stays as the agent last said. */
  busy?: boolean;
  /** Why a change cannot be made now (the agent is mid-turn, cannot switch); the picker only shows. */
  blocked?: string | null;
  /** The switch of ultracode shows (on a model that runs it); false where the start does not take the mode. */
  offersUltracode?: boolean;
  /** The mode an ask waits for the agent to turn to; null or absent when none waits. value.ultracode is the mode seen. */
  ultracodeAsked?: boolean | null;
  /** The same of the fast mode and of the permission mode: value.fast and value.permission are what the agent runs. */
  fastAsked?: boolean | null;
  permissionAsked?: PermissionMode | null;
  /** The mode the chat's agent was started in (the record's runsIn): shown when the chat names none, so a running
   *  session shows its own mode and not the machine's default changed since (GitHub #124). */
  runsIn?: PermissionMode | null;
  onChange: (choice: IModelChoice) => void;
  mediaMachine?: MachineId | null;
  onMediaPick?: (media: ProviderMedia) => void;
  /**
   * Several models for one prompt (a beta function, a new chat only): `chosen` is every model of the set, the pill's own
   * first; Shift, Ctrl or ⌘ with a click, or the box before a model, adds it to the set or takes it out; a plain click
   * is the one model, as ever.
   */
  multi?: { chosen: readonly IModelChoice[]; onToggle: (choice: IModelChoice) => void };
  /**
   * A created chat offers the other agents too: a model of one of them is no switch but a handoff of the context to a
   * new chat (`onPick` opens its preview). Absent: only the chat's own agent shows.
   */
  handoff?: {
    agents: readonly IPickerAgent[];
    onPick: (target: IPickerAgent, model: AgentModel) => void;
  } | null;
  /**
   * The machine a new chat starts on, for a person with several: `choices` every machine, the default
   * first; one that cannot take a chat now is dimmed with the word why. Absent: the row does not show.
   */
  machine?: {
    current: string;
    choices: readonly IMachineChoice[];
    onPick: (id: string) => void;
  } | null;
  /**
   * Another kind of chat beside the agents' («ChatGPT», a plain chat on the person's own plan): a tab after
   * the agents' with its plan's models, and a row under the depth that opens it. A model picked closes the picker and
   * hands over; `signIn` stands in the tab while no account is signed in. Absent: neither shows.
   */
  extra?: IPickerExtra | null;
  /**
   * The chat's limits: the pill's outline fills as the five-hour window is spent, and the popover shows the
   * windows with their resets under the depth. Absent: a plain border and no card.
   */
  limits?: LimitsView | null;
}

export interface IPickerExtra {
  label: string;
  sub: string;
  /** The plan's models; null while they come or while nobody is signed in. */
  models: readonly { id: string; label: string }[] | null;
  /** The sign-in, right in the tab, while no account is signed in; null when one is. */
  signIn: ReactNode;
  /** Starts the chat with the model; `voice` also begins the live voice in it (the wave of «Разговор»). */
  onPick: (model: string | null, opts?: { voice?: boolean }) => void;
}

/** The key of the extra tab among the agents'. */
const EXTRA_KEY = '~chat';

/** The stops of a model's slider, in the order of the protocol's efforts. */
const stopsOf = (model: AgentModel | null): Effort[] =>
  model ? EFFORTS.filter((effort) => model.efforts.includes(effort)) : [];

/** What the row says under the name while a turn of the switch waits for the agent. */
const ULTRACODE_WAITS = {
  on: 'next.picker.ultracodeWaitsOn',
  off: 'next.picker.ultracodeWaitsOff',
} as const;
const FAST_WAITS = { on: 'next.picker.fastWaitsOn', off: 'next.picker.fastWaitsOff' } as const;

/** The mark of each permission mode on its segment. */
const PERMISSION_ICON: Readonly<Record<PermissionMode, string>> = {
  plan: 'list-checks',
  ask: 'shield-check',
  bypass: 'shield-off',
} as const;

const ModelPicker = ({
  value,
  agents,
  locked,
  busy,
  blocked,
  offersUltracode = true,
  ultracodeAsked = null,
  fastAsked = null,
  permissionAsked = null,
  runsIn = null,
  onChange,
  mediaMachine,
  onMediaPick,
  multi,
  handoff = null,
  machine = null,
  extra = null,
  limits = null,
}: IModelPickerProps) => {
  const [open, setOpen] = useState(false);
  const media = useProviderMedia(mediaMachine);
  useCoverField(open);
  const [view, setView] = useState<TView>(VIEW.effort);
  const [browse, setBrowse] = useState(choiceAgentKey(value));
  const { mounted, state } = usePresentFlag(open, EXIT_MS);
  const anchorRef = useRef<HTMLDivElement>(null);
  const [pill, setPill] = useState<HTMLButtonElement | null>(null);
  const popRef = useRef<HTMLDivElement>(null);
  const sliderRef = useRef<HTMLDivElement>(null);
  const segRef = useRef<HTMLDivElement>(null);

  const agent = agents.find((a) => agentKey(a) === choiceAgentKey(value)) ?? agents[0];
  // The agents of the second screen: the chat's own, then those a handoff goes to.
  const listed = handoff
    ? [...agents, ...handoff.agents.filter((a) => !agents.some((own) => agentKey(own) === agentKey(a)))]
    : agents;
  const segmented = !locked || listed.length > 1;
  const model = modelOf(agent, value.model);
  // The depth is the one the chat is known to run at: a model's default is not made up for a chat that never said.
  const effort = value.effort;
  const stops = stopsOf(model);
  const step = effort ? stops.indexOf(effort) : -1;
  const browseIndex =
    extra && browse === EXTRA_KEY
      ? listed.length
      : Math.max(
          0,
          listed.findIndex((a) => agentKey(a) === browse),
        );
  // The tabs are vendors; OpenAI's ways of working are a row under its tab (picker-groups.ts).
  const groups = pickerGroups(listed, agentKey, extra ? EXTRA_KEY : null);
  const group = groupOfKey(groups, browse) ?? groups[0];
  const groupIndex = Math.max(0, groups.indexOf(group));
  const openGroup = (g: IPickerGroup) => {
    if (g.members.some((m) => m.key === browse)) return;
    const first = g.members[0];
    if (first) setBrowse(first.key);
  };
  // The agent strip scrolls when the agents do not fit: the backing is placed by measure and the chosen one is brought in.
  useLayoutEffect(() => {
    const seg = segRef.current;
    const item = seg?.querySelectorAll<HTMLElement>('.hx-seg__item')[groupIndex];
    if (!seg || !item) return;
    seg.style.setProperty('--gx', `${item.offsetLeft}px`);
    seg.style.setProperty('--gw', `${item.offsetWidth}px`);
    seg.scrollLeft = Math.max(0, item.offsetLeft - (seg.clientWidth - item.offsetWidth) / 2);
  }, [groupIndex, groups.length, view]);
  const frozen = !!blocked || !!busy;
  const ultracodeOffered = offersUltracode && model?.ultracode === true;
  const ultracode = ultracodeOffered && value.ultracode;
  // An ask that would turn the mode the other way and is not confirmed yet; null when none waits.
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
  const permission = sessionPermission ?? agent.defaultPermission ?? 'ask';
  const permissionWaits = permissionAsked !== null && permissionAsked !== permission ? permissionAsked : null;
  const permissionShown = permissionWaits ?? permission;
  const permissionHint = t('next.picker.permissionWaits');
  // Which setting the segment is: a running chat keeps the mode it runs in, whatever the machine's default is now (#124).
  const permissionScope = t(
    locked && sessionPermission != null
      ? 'next.picker.permissionScope.session'
      : value.permission
        ? 'next.picker.permissionScope.chat'
        : 'next.picker.permissionScope.machine',
    { mode: t(`next.picker.permission.${permission}`) },
  );
  const catalogLine = catalogNote(agent);
  // What a change sends keeps the asks of the other modes that still wait: a turn of one control does not take them back.
  const keep = {
    ...(fastWaits !== null ? { fast: fastWaits } : {}),
    ...(permissionWaits !== null ? { permission: permissionWaits } : {}),
  };
  // Where the thumb and the stops stand, for any number of stops (each model has its own count).
  const along = (i: number) => String(stops.length > 1 ? i / (stops.length - 1) : 0);
  useLayoutEffect(() => {
    const slider = sliderRef.current;
    if (!slider || step < 0) return;
    slider.style.setProperty('--p', along(step));
  });

  // Keep the current view during the exit animation; reopening resets it below.
  const close = () => setOpen(false);
  useOnePopover(open, close);
  const toggle = () => {
    if (open) {
      close();
      return;
    }
    setView(VIEW.effort);
    setBrowse(choiceAgentKey(value));
    setOpen(true);
  };
  const setStep = (i: number) => {
    if (frozen || stops.length === 0) return;
    const next = stops[Math.max(0, Math.min(stops.length - 1, i))];
    if (next !== effort) onChange({ ...value, ...keep, effort: next });
  };

  // Outside press and Esc close; arrows move the depth on its screen.
  useEffect(() => {
    if (!open) return;
    const onDown = (event: PointerEvent) => {
      if (!anchorRef.current?.contains(event.target as Node)) close();
    };
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') close();
      if (view === VIEW.effort && (event.key === 'ArrowRight' || event.key === 'ArrowLeft')) {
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

  // The popover's height follows the active screen; in the carousel only the visible list counts.
  useLayoutEffect(() => {
    const pop = popRef.current;
    if (!pop) return;
    const pane = pop.querySelector<HTMLElement>('.hx-picker__pane[data-active="true"]');
    if (!pane) return;
    // The content's own height, not the box's: an active screen is capped by --hx-picker-max from the last pass, and
    // taking the capped box minus the other lists' extra height shrank the popup to a stub (one model row).
    let height = pane.scrollHeight;
    const carousel = pane.querySelector<HTMLElement>('.hx-carousel');
    const list = carousel?.querySelector<HTMLElement>('.hx-options[data-active="true"]');
    if (carousel && list) height -= carousel.offsetHeight - list.offsetHeight;
    // It always fits the window: over the pill while there is room, under it when there is more room there, and
    // scrolled inside (the limits stuck to its foot) when neither side holds it whole.
    const anchor = anchorRef.current?.getBoundingClientRect();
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
  });

  const stepAt = (x: number) => {
    const slider = sliderRef.current;
    if (!slider || stops.length < 2) return;
    const box = slider.getBoundingClientRect();
    const p = (x - box.left - box.height / 2) / (box.width - box.height);
    setStep(Math.round(p * (stops.length - 1)));
  };
  const onSliderDown = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (frozen) return;
    event.currentTarget.setPointerCapture(event.pointerId);
    stepAt(event.clientX);
  };
  const onSliderMove = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (event.currentTarget.hasPointerCapture(event.pointerId)) stepAt(event.clientX);
  };

  // Another agent of a created chat is a handoff: the preview opens, the chat stays as it is.
  const crosses = (target: IPickerAgent) => locked && agentKey(target) !== choiceAgentKey(value);
  const pick = (target: IPickerAgent, next: AgentModel, add = false) => {
    if (handoff && crosses(target)) {
      close();
      handoff.onPick(target, next);
      return;
    }
    if (frozen) return;
    if (add && multi) {
      multi.onToggle(withModel(value, target, next));
      return;
    }
    onChange(withModel(value, target, next));
    setView(VIEW.effort);
  };
  const chosenKeys = new Set((multi?.chosen ?? []).map(choiceKey));
  const isChosen = (target: IPickerAgent, m: AgentModel) =>
    multi
      ? chosenKeys.has(choiceKey({ provider: target.provider, profile: target.profile, model: m.id }))
      : agentKey(target) === choiceAgentKey(value) && m.id === value.model;
  const more = multi ? multi.chosen.length - 1 : 0;
  const startsOn = machine?.choices.find((c) => c.id === machine.current) ?? null;

  // Another chat's model (or depth) changes the pill's words: they fade in (keyed, styles/composer.css) and the pill
  // eases to its new width instead of jumping.
  const name = modelName(agent, value.model);
  useGlide(
    pill,
    [name, effort ?? '', more, agent.vendor ?? value.provider, ultracode, fast].join('|'),
    'width',
  );

  // The limits in the pill's hint (the bars by the context ring show them in the field).
  const nowSec = useNow() / 1000;
  const limitsTip =
    limits?.state === 'ready'
      ? windowsOf(limits.limits, nowSec)
          .map((w) => `${windowShort(w.kind)} ${leftOf(w.window)}%`)
          .join(' · ')
      : '';

  const hint = (): string => {
    if (blocked) return blocked;
    if (stops.length === 0) return t('next.picker.effortNone');
    return effort ? effortHint(effort) : t('next.picker.effortUnknownHint');
  };

  return (
    <div className="hx-picker-anchor" ref={anchorRef}>
      <button
        ref={setPill}
        type="button"
        className="hx-model hx-tipped"
        data-ultracode={ultracode || undefined}
        aria-expanded={open}
        aria-haspopup="dialog"
        aria-busy={busy || undefined}
        onClick={toggle}
      >
        {!open && (
          <span className="hx-tip">
            {limitsTip ? `${t('next.composer.modelTip')} · ${limitsTip}` : t('next.composer.modelTip')}
          </span>
        )}
        <i className="hx-agent" data-agent={agent.vendor ?? value.provider} aria-hidden="true" />
        {ultracode && (
          <i
            className="hx-icon hx-model__ultra"
            data-i="workflow"
            data-size="sm"
            role="img"
            aria-label={t('next.picker.ultracode')}
          />
        )}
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
        {more > 0 && <span className="hx-model__more">{`+${more}`}</span>}
        <Icon name="chevron-down" size="sm" className="hx-model__chev" />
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
            <div className="hx-picker__pane" data-pane="effort" data-active={view === VIEW.effort}>
              <div className="hx-picker__top">
                <button
                  type="button"
                  className="hx-picker__center"
                  onClick={() => {
                    setBrowse(choiceAgentKey(value));
                    setView(VIEW.models);
                  }}
                >
                  <span className="hx-picker__model">
                    <i className="hx-agent" data-agent={agent.vendor ?? value.provider} aria-hidden="true" />
                    <span className="hx-picker__model-text">{modelLine(agent, value.model)}</span>
                    <Icon name="chevron-right" size="sm" />
                  </span>
                </button>
              </div>
              {stops.length > 1 && (
                <>
                  <div
                    ref={sliderRef}
                    className="hx-effort"
                    data-n={stops.length}
                    data-p={step < 0 ? undefined : step}
                    data-frozen={frozen || undefined}
                    role="slider"
                    aria-label={t('next.picker.effortLabel')}
                    aria-valuemin={0}
                    aria-valuemax={stops.length - 1}
                    aria-valuenow={step < 0 ? undefined : step}
                    aria-valuetext={effort ? effortLabel(effort) : t('next.picker.effortUnknown')}
                    aria-disabled={frozen || undefined}
                    title={hint()}
                    onPointerDown={onSliderDown}
                    onPointerMove={onSliderMove}
                  >
                    <div className="hx-effort__fill" />
                    {stops.map((stop, i) => (
                      <button
                        key={stop}
                        type="button"
                        tabIndex={-1}
                        className="hx-effort__stop"
                        data-k={i}
                        ref={(el) => el?.style.setProperty('--k', along(i))}
                        data-on={i <= step}
                        aria-label={effortLabel(stop)}
                      />
                    ))}
                    <div className="hx-effort__thumb" />
                  </div>
                  <div
                    className="hx-effort__labels"
                    ref={(el) => el?.style.setProperty('--n', String(stops.length))}
                    aria-hidden="true"
                  >
                    {stops.map((stop) => (
                      <span
                        key={stop}
                        className="hx-effort__label"
                        data-chosen={stop === effort || undefined}
                      >
                        {effortLabel(stop)}
                      </span>
                    ))}
                  </div>
                </>
              )}
              {/* The depth's words are the slider's hint; a line stays only where there is no slider to hover. */}
              {(blocked || stops.length < 2) && <div className="hx-picker__hint">{hint()}</div>}
              <div className="hx-perm" data-frozen={frozen || undefined}>
                <div className="hx-picker__hint">{permissionScope}</div>
                <div
                  className="hx-perm__seg"
                  role="radiogroup"
                  aria-label={t('next.picker.permissionLabel')}
                  ref={(el) =>
                    el?.style.setProperty('--i', String(PERMISSION_MODES.indexOf(permissionShown)))
                  }
                >
                  <span className="hx-perm__glider" />
                  {PERMISSION_MODES.map((mode) => (
                    <button
                      key={mode}
                      type="button"
                      role="radio"
                      className="hx-perm__item"
                      aria-checked={mode === permissionShown}
                      data-mode={mode}
                      title={t(`next.picker.permissionHint.${mode}`)}
                      disabled={
                        // Antigravity without its bridge runs ask and plan only; beside the bridge (it switches
                        // models live) it takes bypass too.
                        frozen ||
                        (value.provider === 'antigravity' &&
                          !agent?.canSwitch &&
                          mode !== 'ask' &&
                          mode !== 'plan')
                      }
                      onClick={() => {
                        if (mode !== permissionShown) onChange({ ...value, ...keep, permission: mode });
                      }}
                    >
                      <Icon name={PERMISSION_ICON[mode]} size="sm" />
                      <span className="hx-perm__name">{t(`next.picker.permission.${mode}`)}</span>
                    </button>
                  ))}
                </div>
                {/* What a mode does is its hint; a line only while a change waits for the agent. */}
                {permissionWaits !== null && (
                  <div className="hx-perm__hint" data-pending>
                    {permissionHint}
                  </div>
                )}
              </div>
              {(fastOffered || ultracodeOffered) && (
                <div className="hx-picker__chips">
                  {fastOffered && (
                    <Tooltip label={fastHint}>
                      <button
                        type="button"
                        role="switch"
                        className="hx-picker__chip"
                        aria-checked={fastWaits ?? fast}
                        data-mode="fast"
                        data-on={fast || undefined}
                        data-pending={fastWaits !== null || undefined}
                        disabled={frozen}
                        onClick={() => onChange({ ...value, ...keep, fast: !(fastWaits ?? fast) })}
                      >
                        <Icon name="zap" size="sm" className="hx-picker__chip-ic" />
                        <span className="hx-picker__chip-name">{t('next.picker.fastChip')}</span>
                      </button>
                    </Tooltip>
                  )}
                  {ultracodeOffered && (
                    <Tooltip label={ultraHint}>
                      <button
                        type="button"
                        role="switch"
                        className="hx-picker__chip"
                        aria-checked={switchOn}
                        data-mode="ultracode"
                        data-on={ultracode || undefined}
                        data-pending={asked !== null || undefined}
                        disabled={frozen}
                        onClick={() => onChange({ ...value, ...keep, ultracode: !switchOn })}
                      >
                        <Icon name="workflow" size="sm" className="hx-picker__chip-ic" />
                        <span className="hx-picker__chip-name">{t('next.picker.ultracode')}</span>
                      </button>
                    </Tooltip>
                  )}
                </div>
              )}
              {extra && (
                <button
                  type="button"
                  className="hx-picker__vm"
                  onClick={() => {
                    setBrowse(EXTRA_KEY);
                    setView(VIEW.models);
                  }}
                >
                  <i className="hx-agent hx-picker__vm-ic" data-agent="codex" aria-hidden="true" />
                  <span className="hx-picker__vm-name">
                    {extra.label} · {extra.sub}
                  </span>
                  <Icon name="chevron-right" size="sm" className="hx-picker__vm-chev" />
                </button>
              )}
              {machine && startsOn && (
                <button type="button" className="hx-picker__vm" onClick={() => setView(VIEW.machines)}>
                  <Icon name="server" size="sm" className="hx-picker__vm-ic" />
                  <span className="hx-picker__vm-name">
                    {t('next.picker.machineOn', { machine: startsOn.name })}
                  </span>
                  <Icon name="chevron-right" size="sm" className="hx-picker__vm-chev" />
                </button>
              )}
              {limits && (
                <div className="hx-picker__limits">
                  <LimitsBrief view={limits} model={value.model} />
                </div>
              )}
            </div>

            <div className="hx-picker__pane" data-pane="models" data-active={view === VIEW.models}>
              <div className="hx-picker__head">
                <button
                  type="button"
                  className="hx-picker__back"
                  aria-label={t('next.picker.back')}
                  onClick={() => setView(VIEW.effort)}
                >
                  <Icon name="chevron-left" size="sm" />
                  <span>{segmented ? t('next.picker.agentModelTitle') : t('next.picker.modelTitle')}</span>
                </button>
              </div>
              {segmented && (
                <div className="hx-seg" ref={segRef}>
                  <span className="hx-seg__glider" />
                  {groups.map((g) => (
                    <button
                      key={g.key}
                      type="button"
                      className="hx-seg__item"
                      aria-pressed={g === group}
                      onClick={() => openGroup(g)}
                    >
                      <i
                        className="hx-agent"
                        data-agent={g.agent ? (g.agent.vendor ?? g.agent.provider) : 'codex'}
                        aria-hidden="true"
                      />
                      {g.agent ? g.agent.short : t('next.picker.openai')}
                    </button>
                  ))}
                </div>
              )}
              {segmented && group && group.members.length > 1 && (
                <div className="hx-picker__modes" role="group" aria-label={t('next.picker.modeTitle')}>
                  {group.members.map((m) => (
                    <button
                      key={m.key}
                      type="button"
                      className="hx-picker__mode"
                      aria-pressed={m.key === browse}
                      onClick={() => setBrowse(m.key)}
                    >
                      {t(`next.picker.mode.${m.mode ?? OPENAI_MODE.harnessly}`)}
                    </button>
                  ))}
                </div>
              )}
              <div className="hx-carousel">
                <div
                  className="hx-carousel__track"
                  ref={(el) => el?.style.setProperty('--a', String(browseIndex))}
                >
                  {listed.map((a, index) => {
                    const active = index === browseIndex;
                    const across = crosses(a);
                    const operations =
                      onMediaPick && a.profile
                        ? (media ?? []).filter((row) => row.profileId === a.profile)
                        : [];
                    return (
                      <div key={agentKey(a)} className="hx-options" data-active={active} role="listbox">
                        {!a.available && <div className="hx-options__note">{unavailableNote(a)}</div>}
                        {/* One sign-in for all of OpenAI (the ChatGPT login), right here. */}
                        {!a.available && openAIMode(a) && extra?.signIn}
                        {a.available && across && (
                          <div className="hx-options__note">
                            {t('next.handoff.pickNote', { agent: a.short })}
                          </div>
                        )}
                        {a.available &&
                          a.models
                            .filter((m) => !operations.some((row) => row.chatModel === m.id))
                            .map((m) => (
                              <div key={m.id} className="hx-option-row" data-multi={multi ? '' : undefined}>
                                {multi && !across && (
                                  <button
                                    type="button"
                                    role="checkbox"
                                    className="hx-option__box"
                                    tabIndex={active ? 0 : -1}
                                    disabled={frozen || (!!a.profile && !!mediaMachine && media === null)}
                                    aria-checked={isChosen(a, m)}
                                    aria-label={t('next.picker.multiAdd', { model: m.label })}
                                    onClick={() => pick(a, m, true)}
                                  >
                                    <Icon name="check" size="sm" />
                                  </button>
                                )}
                                <button
                                  type="button"
                                  role="option"
                                  className="hx-option"
                                  tabIndex={active ? 0 : -1}
                                  disabled={
                                    (frozen && !across) || (!!a.profile && !!mediaMachine && media === null)
                                  }
                                  data-handoff={across || undefined}
                                  aria-selected={isChosen(a, m)}
                                  onClick={(event) =>
                                    pick(a, m, event.shiftKey || event.ctrlKey || event.metaKey)
                                  }
                                >
                                  <span className="hx-option__text">
                                    <span className="hx-option__name">{m.label}</span>
                                    {across && (
                                      <span className="hx-option__desc">
                                        {t('next.handoff.pickOption', { agent: a.short })}
                                      </span>
                                    )}
                                    {!across && modelHint(m.id, m.hint) && (
                                      <span className="hx-option__desc">{modelHint(m.id, m.hint)}</span>
                                    )}
                                  </span>
                                  {across ? (
                                    <Icon name="arrow-left-right" size="sm" className="hx-option__go" />
                                  ) : (
                                    <Icon name="check" size="sm" className="hx-option__check" />
                                  )}
                                </button>
                              </div>
                            ))}
                        {operations.map((row) => (
                          <button
                            key={row.model + ':' + row.operation}
                            type="button"
                            className="hx-option"
                            role="option"
                            aria-selected={false}
                            tabIndex={active ? 0 : -1}
                            disabled={!!busy || !!row.unavailable}
                            onClick={() => {
                              close();
                              onMediaPick?.(row);
                            }}
                          >
                            <span className="hx-option__text">
                              <span className="hx-option__name">{row.model}</span>
                              <span className="hx-option__desc">
                                {t(`next.providerMedia.${row.unavailable || row.operation}`)}
                              </span>
                            </span>
                          </button>
                        ))}
                      </div>
                    );
                  })}
                  {extra && (
                    <div className="hx-options" data-active={browse === EXTRA_KEY} role="listbox">
                      {extra.signIn}
                      {!extra.signIn && extra.models === null && (
                        <div className="hx-options__note">{t('next.picker.chatLoading')}</div>
                      )}
                      {!extra.signIn &&
                        extra.models?.map((m) => (
                          <div key={m.id} className="hx-option-row">
                            <button
                              type="button"
                              role="option"
                              className="hx-option"
                              tabIndex={browse === EXTRA_KEY ? 0 : -1}
                              aria-selected={false}
                              onClick={() => {
                                setOpen(false);
                                extra.onPick(m.id);
                              }}
                            >
                              <span className="hx-option__text">
                                <span className="hx-option__name">{m.label}</span>
                              </span>
                              <Icon name="arrow-right" size="sm" className="hx-option__go" />
                            </button>
                          </div>
                        ))}
                    </div>
                  )}
                </div>
              </div>
              {multi && <div className="hx-picker__hint">{t('next.picker.multiHint')}</div>}
              {catalogLine && <div className="hx-picker__hint">{catalogLine}</div>}
              {blocked && <div className="hx-picker__hint">{blocked}</div>}
            </div>

            {machine && (
              <div className="hx-picker__pane" data-pane="machines" data-active={view === VIEW.machines}>
                <div className="hx-picker__head">
                  <button
                    type="button"
                    className="hx-picker__back"
                    aria-label={t('next.picker.back')}
                    onClick={() => setView(VIEW.effort)}
                  >
                    <Icon name="chevron-left" size="sm" />
                    <span>{t('next.picker.machineTitle')}</span>
                  </button>
                </div>
                <div className="hx-options" data-active="true" role="listbox">
                  {machine.choices.map((c) => (
                    <button
                      key={c.id}
                      type="button"
                      role="option"
                      className="hx-option"
                      tabIndex={view === VIEW.machines ? 0 : -1}
                      disabled={c.off}
                      aria-selected={c.id === machine.current}
                      onClick={() => {
                        machine.onPick(c.id);
                        setView(VIEW.effort);
                      }}
                    >
                      <span className="hx-option__text">
                        <span className="hx-option__name">{c.name}</span>
                        {c.note && <span className="hx-option__desc">{c.note}</span>}
                      </span>
                      <Icon name="check" size="sm" className="hx-option__check" />
                    </button>
                  ))}
                </div>
                <div className="hx-picker__hint">{t('next.picker.machineHint')}</div>
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  );
};

export default ModelPicker;
