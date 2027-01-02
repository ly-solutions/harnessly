// The agent's work inside a turn, compact (not a log): a thought, one line per tool with its output
// on a click, a run of tools folded into «K actions», subagents, dynamic workflows, a compaction divider and notices.
import type { MachineId } from '@/next/protocol/v2';
import { memo, useContext, useEffect, useState, type ReactNode } from 'react';
import Md from '@/next/features/chat/md';
import type {
  AnswersEntry,
  CompactionEntry,
  Entry,
  NoticeEntry,
  SubagentEntry,
  ThinkEntry,
  ToolEntry,
} from '@/next/features/chat/types';
import { ImageCard, ImageHost, imageEntryOf } from '@/next/features/chat/image-card';
import BrowserCard, { isBrowserTool } from '@/next/features/chat/browser-card';
import SubsBlock from '@/next/features/subagents/subs-block';
import WorkflowCard from '@/next/features/workflows/workflow-card';
import PeerNotes from '@/next/features/chat/peer-note';
import SystemNote, { SYSTEM_NOTE } from '@/next/features/chat/system-note';
import ErrorLine, { errorHeadline } from '@/next/features/chat/error-line';
import { clip, parseErrorText } from '@/next/features/chat/error-text';
import { HOOK_FAILED, readHookNotice } from '@/next/features/chat/hook-notice';
import { parsePeerOut } from '@/next/features/chat/peer';
import { PeerOutStep } from '@/next/features/chat/peer-card';
import { parseAskCall } from '@/next/features/asks/parse';
import { AskStep } from '@/next/features/asks/ask-step';
import AppCard from '@/next/features/app-views/app-card';
import { parseAppCard, parseHubCard } from '@/next/features/app-views/card';
import HubCard from '@/next/features/app-views/hub-card';
import ChatWidget from '@/next/features/app-views/chat-widget';
import CardOutput, { cardOutputPending } from '@/next/features/app-views/card-output';
import { setHookOff, useInstalledApps } from '@/next/features/app-views/api';
import { type IGuardDenial, parseGuardDenial } from '@/next/features/app-views/guard-denial';
import { parseWidgetRefs } from '@/next/features/app-views/widgets';
import { loadOutput } from '@/next/commands/pages';
import CopyButton from '@/next/features/chat/copy-button';
import {
  groupLabel,
  isCodeStep,
  type IStepLine,
  stepLine,
  stepMeta,
  stepPreview,
} from '@/next/features/chat/step-line';
import Icon, { type TIconName } from '@/next/ui/icon';
import { useSeen } from '@/next/ui/presence';
import { plural, t } from '@/next/i18n';
import { cutBySize } from '@/next/i18n/format';

/** How a tool reads in the feed: an icon and a verb, by the tool's name in the agent (Claude and Codex). */
const TOOL_KINDS = [
  // Delegating a chat and following it up (the runtime's MCP tools): before «read», which would take read_conversation.
  {
    re: /^(delegate_task|read_conversation|send_to_conversation|wait_conversation|list_children|answer_gate)$/,
    icon: 'workflow',
    key: 'next.tool.delegated',
  },
  { re: /^(bash|shell|exec|local_shell|run)/i, icon: 'terminal', key: 'next.tool.run' },
  { re: /^(read|view|cat|notebookread)/i, icon: 'eye', key: 'next.tool.read' },
  {
    re: /^(edit|write|multiedit|apply_patch|notebookedit|str_replace)/i,
    icon: 'file-pen',
    key: 'next.tool.edit',
  },
  { re: /^(grep|glob|search|ls|find)/i, icon: 'search', key: 'next.tool.search' },
  { re: /^(web|fetch)/i, icon: 'globe', key: 'next.tool.web' },
  { re: /^chrome_/i, icon: 'agent-browser', key: 'next.tool.browser' },
  { re: /^(task|agent)/i, icon: 'workflow', key: 'next.tool.agent' },
  { re: /^(todo|plan|update_plan)/i, icon: 'list-checks', key: 'next.tool.plan' },
] as const satisfies readonly { re: RegExp; icon: TIconName; key: string }[];

export const toolView = (tool: string): { icon: TIconName; label: string } => {
  const kind = TOOL_KINDS.find((item) => item.re.test(tool.replace(/^mcp__\w+__/, '')));
  if (kind) return { icon: kind.icon, label: t(kind.key) };
  return { icon: 'square-terminal', label: tool.replace(/^mcp__(\w+)__/, '$1 · ') };
};

/** The runtime's step of a command the person typed: «/compact», or «/! ls» for a bash-mode line («! ls»). */
const SHELL_LINE = '/!';

/** How a step reads: a bash-mode line the person typed runs a command, as the agent's own Bash does. */
export const stepView = (entry: ToolEntry): { icon: TIconName; label: string; detail: string } => {
  const shell =
    entry.tool === 'command' && (entry.summary === SHELL_LINE || entry.summary.startsWith(`${SHELL_LINE} `));
  if (!shell) return { ...toolView(entry.tool), detail: entry.summary };
  return { ...toolView('Bash'), detail: entry.summary.slice(SHELL_LINE.length).trim() };
};

/** The line of a refused call: an app's hook stopped it, or a rule of an app (or of the chat's apps) did. */
const guardLabel = (denial: IGuardDenial, label: string): string => {
  if (denial.rule === 'hook') return t('next.tool.hookStopped', { app: denial.app });
  return t(denial.app ? 'next.tool.guarded' : 'next.tool.guardedChat', {
    app: denial.app,
    tool: label.toLowerCase(),
    rule: denial.rule,
  });
};

type THookOff = 'idle' | 'busy' | 'done' | 'failed';

/**
 * «Выключить хук» under an app's stop: the person turns the app's hook off on the machine of the chat. The mark comes in
 * a tool's text, which a command can print too, so the button shows only for an installed app that holds hooks.agent,
 * under that app's own name from the machine's list.
 */
const HookOff = ({ machine, app }: { machine: MachineId; app: string }) => {
  const { list } = useInstalledApps(machine);
  const [state, setState] = useState<THookOff>('idle');
  const known = list?.apps.find((a) => a.id === app && a.permissions.includes('hooks.agent'));
  if (!known) return null;
  if (state === 'done') return <span className="hx-tool__act-note">{t('next.tool.hookOffDone')}</span>;
  return (
    <button
      type="button"
      className="hx-tool__act"
      disabled={state === 'busy'}
      onClick={() => {
        setState('busy');
        setHookOff(machine, app, true).then(
          () => setState('done'),
          () => setState('failed'),
        );
      }}
    >
      {t(state === 'failed' ? 'next.tool.hookOffFailed' : 'next.tool.hookOff', { app: known.name })}
    </button>
  );
};

/** The hook's switch on the machine the feed shows; a feed of no machine has none. */
const HookOffHere = ({ app }: { app: string }) => {
  const host = useContext(ImageHost);
  return host === null ? null : <HookOff machine={host.machine} app={app} />;
};

/**
 * the rest of a cut output. It is read from the cluster's copy (the machine only when the copy has not got it
 * whole and the machine is there), so it opens with the machine off; the step in the store gets it.
 */
const WholeOutput = ({ entry }: { entry: ToolEntry }) => {
  const host = useContext(ImageHost);
  const [state, setState] = useState<'idle' | 'busy' | 'failed'>('idle');
  if (host === null) return null;
  return (
    <button
      type="button"
      className="hx-tool__act"
      disabled={state === 'busy'}
      onClick={() => {
        setState('busy');
        loadOutput(host.machine, host.conv, entry.id).then(
          (res) => setState('ok' in res ? 'idle' : 'failed'),
          () => setState('failed'),
        );
      }}
    >
      {t(state === 'failed' ? 'next.tool.showAllFailed' : 'next.tool.showAll')}
    </button>
  );
};

const MCP_PREFIX = 'mcp__';

/** Now, every second while on: a running step counts how long it has been going. */
const useNowWhile = (on: boolean): number => {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!on) return undefined;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [on]);
  return now;
};

/** A step's line in words: the agent's description of a command, or the verb and what it works on. */
export const lineOf = (entry: ToolEntry): IStepLine => stepLine(entry, stepView(entry).detail);

/** The whole command of a shell step, with its copy button: the line shows its meaningful part only. */
const CommandBlock = ({ command }: { command: string }) => (
  <div className="hx-tool__cmd">
    <div className="hx-tool__cmdhead">
      <span>{t('next.tool.command')}</span>
      <CopyButton text={command} />
    </div>
    <pre className="hx-tool__cmdtext">{command}</pre>
  </div>
);

const ToolStep = memo(({ entry }: { entry: ToolEntry }) => {
  const [open, setOpen] = useState(false);
  const seen = useSeen(open);
  const { icon, label } = stepView(entry);
  const line = lineOf(entry);
  const denial = entry.ok === false ? parseGuardDenial(entry.output?.text) : null;
  const text = denial ? denial.reason : entry.output?.text;
  const guardText = denial === null ? null : guardLabel(denial, label);
  // The whole command opens too when the line shows a description, or only the command's meaningful part.
  const command =
    !denial && line.command && (line.title || line.command !== line.detail) ? line.command : null;
  const has = Boolean(text) || command !== null;
  // A failed MCP tool answers with an error text, not with output: one line of the reason, the raw text folded.
  // It is taken apart only once the card was opened.
  const error = entry.ok === false && !denial && text && entry.tool.startsWith(MCP_PREFIX) ? text : null;
  const now = useNowWhile(entry.ok === null);
  const meta = denial ? null : stepMeta(entry, now);
  const preview = denial ? null : stepPreview(entry, line.kind);
  const shownLines = text ? text.split('\n').length : 0;
  const cutLines =
    !denial && !entry.output?.truncated && entry.call?.lines && entry.call.lines > shownLines
      ? entry.call.lines
      : null;
  return (
    <div
      className="hx-tool"
      data-guarded={denial ? 'true' : undefined}
      data-ok={entry.ok === false ? 'false' : undefined}
      data-has={has || undefined}
      aria-expanded={open}
    >
      <button
        type="button"
        className="hx-tool__head"
        disabled={!has}
        title={isCodeStep(entry.tool, entry.summary) ? undefined : (line.command ?? undefined)}
        onClick={() => setOpen((value) => !value)}
      >
        {entry.ok === null ? (
          <span className="hx-tool__spin" aria-hidden="true" />
        ) : (
          <Icon name={icon} size="sm" className="hx-tool__ico" />
        )}
        {guardText !== null ? (
          <span className="hx-tool__label">{guardText}</span>
        ) : (
          <>
            <span className="hx-tool__label" data-title={line.title ? 'true' : undefined}>
              {line.title ?? label}
            </span>
            {line.detail && <code className="hx-tool__detail">{line.detail}</code>}
            {line.fact && <span className="hx-tool__fact">{line.fact}</span>}
          </>
        )}
        <span className="hx-spacer" />
        {meta && (
          <span className="hx-tool__meta" data-failed={meta.failed || undefined}>
            {meta.text}
          </span>
        )}
      </button>
      {preview && (
        <div className="hx-tool__peekwrap">
          <div>
            <button
              type="button"
              className="hx-tool__peek"
              data-failed={preview.failed || undefined}
              tabIndex={open ? -1 : 0}
              onClick={() => setOpen(true)}
            >
              {preview.lines.map((ln, index) => (
                <span key={index} className="hx-tool__peekln">
                  {ln}
                </span>
              ))}
              {preview.more > 0 && (
                <span className="hx-tool__more">{plural(preview.more, 'next.tool.more')}</span>
              )}
            </button>
          </div>
        </div>
      )}
      {denial?.rule === 'hook' && denial.appId && <HookOffHere app={denial.appId} />}
      {has && (
        <div className="hx-tool__body">
          <div>
            {seen && (
              <>
                {command !== null && <CommandBlock command={command} />}
                {text && (
                  <div className="hx-tool__out">
                    {error && <ErrorLine error={parseErrorText(error)} headline={null} />}
                    {!error &&
                      text.split('\n').map((ln, index) => (
                        <div key={index} className="hx-cmd__ln">
                          {ln}
                        </div>
                      ))}
                    {cutLines !== null && (
                      <div className="hx-cmd__ln" data-tone="dim">
                        {plural(cutLines, 'next.tool.shownLines', { shown: shownLines })}
                      </div>
                    )}
                    {entry.output?.truncated && (
                      <div className="hx-cmd__ln" data-tone="dim">
                        {cutBySize(entry.output.truncated.shown, entry.output.truncated.total)}
                      </div>
                    )}
                    {entry.output?.truncated && !denial && <WholeOutput entry={entry} />}
                  </div>
                )}
              </>
            )}
          </div>
        </div>
      )}
    </div>
  );
});

const ToolGroup = memo(
  ({ tools }: { tools: ToolEntry[] }) => {
    const [open, setOpen] = useState(false);
    const seen = useSeen(open);
    const icons = [...new Set(tools.map((tool) => toolView(tool.tool).icon))].slice(0, 3);
    const running = tools.some((tool) => tool.ok === null);
    return (
      <div className="hx-tools" aria-expanded={open}>
        <button type="button" className="hx-tools__head" onClick={() => setOpen((value) => !value)}>
          <span className="hx-tools__icons">
            {running ? (
              <span className="hx-tool__spin" aria-hidden="true" />
            ) : (
              icons.map((icon) => <Icon key={icon} name={icon} size="sm" />)
            )}
          </span>
          <span className="hx-tools__label">{groupLabel(tools, lineOf)}</span>
          <Icon name="chevron-right" size="sm" className="hx-tools__chev" />
        </button>
        <div className="hx-tools__body">
          <div className="hx-tools__list">
            {seen && tools.map((tool) => <ToolStep key={tool.id} entry={tool} />)}
          </div>
        </div>
      </div>
    );
  },
  (before, after) =>
    before.tools.length === after.tools.length &&
    before.tools.every((tool, index) => tool === after.tools[index]),
);

const Think = ({ entry, streaming }: { entry: ThinkEntry; streaming: boolean }) => (
  <div className="hx-think">
    <Icon name="lightbulb" size="sm" />
    <div className="hx-think__body">
      <Md md={entry.text} streaming={streaming} />
    </div>
  </div>
);

export const Compaction = ({ entry, live = false }: { entry: CompactionEntry; live?: boolean }) => {
  const [open, setOpen] = useState(false);
  const before = entry.tokensBefore === null ? null : Math.round(entry.tokensBefore / 1000);
  const after = entry.tokensAfter === null ? null : Math.round(entry.tokensAfter / 1000);
  let meta = '';
  if (before !== null && after !== null) meta = t('next.compaction.meta', { before, after });
  return (
    <div className="hx-compact" data-live={String(live)} aria-expanded={open}>
      <button
        type="button"
        className="hx-compact__line"
        disabled={live || entry.keep.length === 0}
        onClick={() => setOpen((value) => !value)}
      >
        <span className="hx-compact__rule" />
        <span className="hx-compact__pill">
          <Icon name="fold-vertical" size="sm" />
          <span className="hx-compact__label">
            {live ? t('next.compaction.live') : t('next.compaction.done')}
          </span>
          {meta && <span className="hx-compact__meta">{meta}</span>}
          {!live && entry.keep.length > 0 && (
            <Icon name="chevron-down" size="sm" className="hx-compact__chev" />
          )}
        </span>
        <span className="hx-compact__rule" />
      </button>
      <div className="hx-compact__body">
        <div className="hx-compact__clip">
          <div className="hx-compact__card">
            <div className="hx-compact__title">{t('next.compaction.keepTitle')}</div>
            {entry.keep.map((item, index) => (
              <div key={index} className="hx-compact__item">
                <Icon name="check" size="sm" />
                <span>{item}</span>
              </div>
            ))}
            <div className="hx-compact__foot">{t('next.compaction.foot')}</div>
          </div>
        </div>
      </div>
    </div>
  );
};

const NOTICE_ICONS: Record<NoticeEntry['level'], TIconName> = {
  info: 'info',
  warn: 'triangle-alert',
  error: 'circle-alert',
};

/** A warning or an error is the agent's raw text of a failed call: it is taken apart; a plain note stays as written. */
const NoticeText = ({ entry }: { entry: NoticeEntry }) => {
  if (entry.level === 'info' || entry.detail === null) return <span>{entry.detail ?? entry.code}</span>;
  const error = parseErrorText(entry.detail);
  return <ErrorLine error={error} headline={errorHeadline(error)} />;
};

/** A hook that failed did not stop the agent: which one, what it printed, and where it is put right. */
const HookNotice = ({ entry }: { entry: NoticeEntry }) => {
  const { hook, said } = readHookNotice(entry.detail);
  return (
    <div className="hx-notice" data-level={entry.level}>
      <Icon name={NOTICE_ICONS[entry.level]} size="sm" />
      <ErrorLine
        error={{ ...parseErrorText(null), reason: said === '' ? null : clip(said), raw: said }}
        headline={t('next.notice.hookFailed', { hook })}
        step={t('next.notice.hookFailedStep')}
      />
    </div>
  );
};

const Notice = ({ entry }: { entry: NoticeEntry }) => (
  <div className="hx-notice" data-level={entry.level}>
    <Icon name={NOTICE_ICONS[entry.level]} size="sm" />
    <NoticeText entry={entry} />
  </div>
);

/** The answered question: a card of stacked question → answer pairs; a multi-choice answer is one line per choice. */
export const Answers = ({ entry, via }: { entry: AnswersEntry; via?: string | null }) => (
  <div className="hx-msg" data-kind="answers">
    <div className="hx-qa">
      <div className="hx-qa__head">
        <Icon name="message-square-text" size="sm" />
        {plural(entry.pairs.length, 'next.answers.title')}
        {via && (
          <span className="hx-qa__via">
            <Icon name="laptop" size="sm" />
            {t('next.answers.via', { device: via })}
          </span>
        )}
      </div>
      {entry.pairs.map((pair, index) => (
        <div key={index} className="hx-qa__pair">
          <div className="hx-qa__q">{pair.q}</div>
          {pair.a
            .split('\n')
            .filter((line) => line.trim() !== '')
            .map((line, lineIndex) => (
              <div key={lineIndex} className="hx-qa__a">
                <Icon name="check" size="sm" />
                <span>{line}</span>
              </div>
            ))}
        </div>
      ))}
    </div>
  </div>
);

/** Three or more tools in a row read as one line; a live turn keeps its last run open to show progress. */
const GROUP_FROM = 3;
// Keep the newest steps, errors and open calls visible. Earlier successes in
// a long running command stream stay accessible in stable, expandable groups.
const KEEP_RECENT = 10;
const SUCCESS_GROUP = 24;

type TStepNode =
  | { kind: 'entry'; entry: Entry }
  | { kind: 'tools'; tools: ToolEntry[] }
  | { kind: 'browser'; tools: ToolEntry[] }
  | { kind: 'subs'; agents: SubagentEntry[] }
  | { kind: 'workflow'; entry: ToolEntry };

/** Claude's Workflow call: a dynamic workflow, drawn as its own card and never folded with the tools. */
export const isWorkflowCall = (entry: Entry): entry is ToolEntry & { tool: 'Workflow' } =>
  entry.t === 'tool' && entry.tool === 'Workflow';

/** Our agent's message to another agent, read off its tool step; null for any other step. */
const peerOutOf = (entry: ToolEntry) =>
  parsePeerOut(entry.tool, entry.summary, entry.ok, entry.output?.text ?? null);

/** An app's card (MCP Apps) that a tool of the app's own server returned: drawn under its step, never folded away. */
const appCardOf = (entry: ToolEntry) => parseAppCard(entry.tool, entry.output?.text ?? null);
/** A connected server's card (MCP Apps) the hub kept: drawn under its step in a sandbox of its own. */
const hubCardOf = (entry: ToolEntry) => parseHubCard(entry.tool, entry.output?.text ?? null);

/** The widget a step showed (widget_show, widget_render or `harnessly widget`): drawn under its step, never folded away. */
const widgetsOf = (entry: ToolEntry) =>
  parseWidgetRefs(entry.tool, entry.call?.command || entry.summary, entry.output?.text ?? null);

/** A question of the agent to a person (`harnessly ask`): its card, not a line among the tools. */
const askCallOf = (entry: ToolEntry) => parseAskCall(entry.tool, entry.summary, entry.output?.text ?? null);

/**
 * One tool call is one step, however many entries carry its id (a transcript that logs the call again): the step stays
 * where the call first stood and takes what the later entry knows (the result), so no copy keeps spinning.
 */
export const dedupeTools = (steps: Entry[]): Entry[] => {
  const first = new Map<string, number>();
  const out: Entry[] = [];
  for (const entry of steps) {
    if (entry.t !== 'tool' || entry.toolUseId === '') {
      out.push(entry);
      continue;
    }
    const at = first.get(entry.toolUseId);
    const kept = at === undefined ? undefined : out[at];
    if (at === undefined || kept?.t !== 'tool') {
      first.set(entry.toolUseId, out.length);
      out.push(entry);
      continue;
    }
    out[at] = {
      ...kept,
      ok: entry.ok ?? kept.ok,
      output: entry.output ?? kept.output,
      summary: kept.summary || entry.summary,
      images: entry.images ?? kept.images,
    };
  }
  return out;
};

export const groupSteps = (rawSteps: Entry[], live: boolean): TStepNode[] => {
  const steps = dedupeTools(rawSteps);
  const out: TStepNode[] = [];
  let run: ToolEntry[] = [];
  const flush = (last: boolean) => {
    if (run.length >= GROUP_FROM && !(live && last)) {
      out.push({ kind: 'tools', tools: run });
    } else if (run.length >= SUCCESS_GROUP + KEEP_RECENT) {
      let start = 0;
      const cutoff = run.length - KEEP_RECENT;
      for (let i = 0; i < cutoff; i++) {
        if (run[i].ok !== true) {
          while (start <= i) out.push({ kind: 'entry', entry: run[start++] });
        } else if (i - start + 1 === SUCCESS_GROUP) {
          out.push({ kind: 'tools', tools: run.slice(start, i + 1) });
          start = i + 1;
        }
      }
      while (start < run.length) out.push({ kind: 'entry', entry: run[start++] });
    } else {
      run.forEach((entry) => out.push({ kind: 'entry', entry }));
    }
    run = [];
  };
  steps.forEach((entry) => {
    if (isWorkflowCall(entry)) {
      flush(false);
      out.push({ kind: 'workflow', entry });
      return;
    }
    if (entry.t === 'tool' && isBrowserTool(entry)) {
      flush(false);
      const prev = out.at(-1);
      if (prev?.kind === 'browser') prev.tools.push(entry);
      else out.push({ kind: 'browser', tools: [entry] });
      return;
    }
    // A message to another agent stays in view: it is not folded into «K actions».
    // A picture card stays in view too: the pictures are the content.
    if (
      entry.t === 'tool' &&
      !peerOutOf(entry) &&
      !askCallOf(entry) &&
      !imageEntryOf(entry) &&
      !appCardOf(entry) &&
      !hubCardOf(entry) &&
      widgetsOf(entry).length === 0 &&
      !cardOutputPending(entry)
    ) {
      run.push(entry);
      return;
    }
    flush(false);
    // Deliveries of other agents that follow each other are one card with a count.
    const prev = out.at(-1);
    if (entry.t === 'peer' && prev?.kind === 'entry' && prev.entry.t === 'peer') {
      prev.entry = { ...prev.entry, peers: [...prev.entry.peers, ...entry.peers] };
      return;
    }
    if (entry.t !== 'subagent') {
      out.push({ kind: 'entry', entry });
      return;
    }
    // Subagents that follow each other are one block.
    const last = out.at(-1);
    if (last?.kind === 'subs') last.agents.push(entry);
    else out.push({ kind: 'subs', agents: [entry] });
  });
  flush(true);
  return out;
};

interface IStepsProps {
  steps: Entry[];
  live: boolean;
  renderGate?: (permissionId: string) => ReactNode;
}

/** A call that draws pictures is a card where the chat knows its machine, else a plain step. */
const ToolOrImages = ({ entry }: { entry: ToolEntry }) => {
  const host = useContext(ImageHost);
  const images = imageEntryOf(entry);
  if (host !== null && images !== null) return <ImageCard entry={images} />;
  return <ToolStep entry={entry} />;
};

/** One step of the work, by kind; answers and the messages steered into the turn are drawn by the turn (see splitAtMessages). */
const Step = memo(
  ({
    entry,
    renderGate,
    streaming,
  }: {
    entry: Entry;
    streaming: boolean;
    renderGate?: (permissionId: string) => ReactNode;
  }) => {
    switch (entry.t) {
      case 'say':
        return <Md md={entry.md} streaming={streaming} />;
      case 'think':
        return <Think entry={entry} streaming={streaming} />;
      case 'tool': {
        const out = peerOutOf(entry);
        if (out) return <PeerOutStep out={out} />;
        const ask = askCallOf(entry);
        if (ask) return <AskStep call={ask} ran={entry.ok !== false} />;
        const widgets = widgetsOf(entry);
        if (widgets.length > 0)
          return (
            <>
              <ToolOrImages entry={entry} />
              {widgets.map((id) => (
                <ChatWidget key={id} id={id} />
              ))}
            </>
          );
        if (cardOutputPending(entry))
          return (
            <>
              <ToolOrImages entry={entry} />
              <CardOutput entry={entry} />
            </>
          );
        const hubCard = hubCardOf(entry);
        if (hubCard)
          return (
            <>
              <ToolOrImages entry={entry} />
              <HubCard card={hubCard} />
            </>
          );
        const card = appCardOf(entry);
        return card ? (
          <>
            <ToolOrImages entry={entry} />
            <AppCard card={card} />
          </>
        ) : (
          <ToolOrImages entry={entry} />
        );
      }
      case 'compaction':
        return <Compaction entry={entry} />;
      case 'notice':
        if (entry.code === SYSTEM_NOTE) return <SystemNote entry={entry} />;
        if (entry.code === HOOK_FAILED) return <HookNotice entry={entry} />;
        return <Notice entry={entry} />;
      case 'answers':
        return <Answers entry={entry} />;
      case 'peer':
        // Another agent's message delivered into the running turn stands where the agent read it.
        return <PeerNotes entry={entry} />;
      case 'gate':
        return renderGate ? <>{renderGate(entry.permissionId)}</> : null;
      default:
        return null;
    }
  },
);

const Steps = ({ steps, live, renderGate }: IStepsProps) => {
  const nodes = groupSteps(steps, live);
  const lastBrowser = nodes.findLastIndex((node) => node.kind === 'browser');
  return (
    <>
      {nodes.map((node, index) => {
        if (node.kind === 'tools') return <ToolGroup key={node.tools[0].id} tools={node.tools} />;
        if (node.kind === 'browser') {
          const active = live && (index === lastBrowser || node.tools.some((entry) => entry.ok === null));
          return <BrowserCard key={node.tools[0].id} tools={node.tools} live={active} />;
        }
        if (node.kind === 'subs') return <SubsBlock key={node.agents[0].id} agents={node.agents} />;
        if (node.kind === 'workflow') return <WorkflowCard key={node.entry.id} entry={node.entry} />;
        return (
          <Step
            streaming={live && index === nodes.length - 1}
            key={node.entry.id}
            entry={node.entry}
            renderGate={renderGate}
          />
        );
      })}
    </>
  );
};

export default memo(Steps);
