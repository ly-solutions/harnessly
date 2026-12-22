// One turn of the agent: live, its work is open and the «Now» block runs under it; finished, the
// work folds into «Worked 4 min · 12 actions» with the answer below, and what it made stays at the bottom. A turn
// that ended without an answer says how: «Turn interrupted» with the reason and Continue / Retry turn, «Stopped by
// you», or that it stopped on the usage limit.
import { Fragment, memo, useContext, useEffect, useState, type ReactNode } from 'react';
import { keepsWork } from '@/next/ui/flight';
import { useSeen } from '@/next/ui/presence';
import Md from '@/next/features/chat/md';
import NowBlock from '@/next/features/chat/now';
import Steps, { isWorkflowCall } from '@/next/features/chat/steps';
import WorkflowCard from '@/next/features/workflows/workflow-card';
import SubsBlock from '@/next/features/subagents/subs-block';
import CopyButton from '@/next/features/chat/copy-button';
import ErrorLine, { errorHeadline, errorStep } from '@/next/features/chat/error-line';
import { isRetryable, parseErrorText, type ParsedError } from '@/next/features/chat/error-text';
import UserMessage from '@/next/features/chat/user-message';
import Outputs, { drawnOf, OutputsContext } from '@/next/features/chat/outputs';
import { LinkCardsInline } from '@/next/features/chat/link-card';
import { BigPictures } from '@/next/features/chat/pictures';
import DelegationCards from '@/next/features/chat/delegation-card';
import type {
  Entry,
  FeedDensity,
  FeedItem,
  TurnFailureCode,
  TurnItem,
  UserEntry,
} from '@/next/features/chat/types';
import Icon from '@/next/ui/icon';
import { Skeleton, useDelayed } from '@/next/ui/skeleton';
import Spinner from '@/next/ui/spinner';
import usePending, { isBusy, PENDING } from '@/next/ui/use-pending';
import { plural, t } from '@/next/i18n';
import { clock, duration } from '@/next/i18n/format';
import '@/next/styles/handoff.css';

const FAILURE_KEYS: Record<TurnFailureCode, string> = {
  'api-error': 'next.turnEnd.apiError',
  'rate-limit': 'next.turnEnd.rateLimit',
  'context-overflow': 'next.turnEnd.contextOverflow',
  'agent-exited': 'next.turnEnd.agentExited',
  unknown: 'next.turnEnd.unknown',
};

export interface ITurnHandlers {
  onToggle: (turnId: string) => void;
  /** Loads a finished turn's steps; resolves true once they are in the store, false when the load failed. */
  onLoadSteps?: (turnId: string) => Promise<boolean>;
  onContinueTurn: (turnId: string) => Promise<unknown>;
  onRetryTurn: (turnId: string) => Promise<unknown>;
  onRetryMessage: (clientId: string) => Promise<unknown>;
  onDeleteMessage: (clientId: string) => Promise<unknown>;
  /** A message that waits for the machine taken back into the field, to be changed and sent again. */
  onEditMessage?: (clientId: string) => Promise<unknown>;
  /** A refused message sent again, as a new one; the refused one goes. */
  onResendMessage?: (clientId: string) => Promise<unknown>;
  renderGate?: (permissionId: string) => ReactNode;
  /** A new chat that branches off after this finished turn; absent where the machine cannot fork. */
  onForkTurn?: (turnId: string) => Promise<unknown>;
}

/** Under a finished answer: «Копировать» and «Ответвить отсюда» (a new chat with the history up to here). */
const TurnActions = ({
  turnId,
  md,
  onFork,
}: {
  turnId: string;
  md: string;
  onFork?: (turnId: string) => Promise<unknown>;
}) => {
  const action = usePending<'fork'>();
  const busy = isBusy(action.phase);
  return (
    <div className="hx-turnacts">
      <CopyButton text={md} />
      {onFork && (
        <button
          type="button"
          className="hx-turnacts__btn hx-tipped"
          aria-label={t('next.handoff.forkHere')}
          aria-busy={busy || undefined}
          disabled={busy}
          onClick={() => void action.run('fork', () => onFork(turnId))}
        >
          {busy ? <Spinner /> : <Icon name="git-fork" size="sm" />}
          <span className="hx-tip">{t('next.handoff.forkHere')}</span>
        </button>
      )}
    </div>
  );
};

/** The codes whose text is a failed call to the model: its kind says more than «model API failure» does. */
const MODEL_CALL: readonly TurnFailureCode[] = ['api-error', 'unknown'];

const TURN_ACTIONS = ['continue', 'retry'] as const;
type TTurnAction = (typeof TURN_ACTIONS)[number];
const ACTION_KEYS: Record<TTurnAction, string> = {
  continue: 'next.turnEnd.continue',
  retry: 'next.turnEnd.retry',
};

/** «Model API failure» in general words, or what the failed call to the model was when its text says so. */
const failureHeadline = (code: TurnFailureCode, error: ParsedError): string =>
  (MODEL_CALL.includes(code) ? errorHeadline(error) : null) ?? t(FAILURE_KEYS[code]);

const TurnEnd = ({ item, handlers }: { item: TurnItem; handlers: ITurnHandlers }) => {
  const action = usePending<TTurnAction>();
  const { turn } = item;
  const busy = isBusy(action.phase);
  if (turn.status === 'interrupted') {
    const at = turn.endedAt === null ? '' : ` · ${clock(turn.endedAt)}`;
    return (
      <div className="hx-turnend" data-kind="stopped" role="status">
        <Icon name="circle-stop" size="sm" className="hx-turnend__ic" />
        <span className="hx-turnend__text">
          <span className="hx-turnend__title">{t('next.turnEnd.stopped') + at}</span>
          {item.endNote && <span className="hx-turnend__why">{item.endNote}</span>}
        </span>
      </div>
    );
  }
  // A restart cut it short and the runtime goes on by itself: the auto line under it is the one status.
  if (turn.status !== 'failed' || item.wentOn) return null;
  const code = turn.failure?.code ?? 'unknown';
  if (code === 'rate-limit') {
    // The usage limit is no breakdown: the limit card under the feed says when the agent goes on and offers the
    // choices, so the turn only notes where it stopped, quietly and without buttons of its own.
    const at = turn.endedAt === null ? '' : ` · ${clock(turn.endedAt)}`;
    return (
      <div className="hx-turnend" data-kind="stopped" role="status">
        <Icon name="clock" size="sm" className="hx-turnend__ic" />
        <span className="hx-turnend__text">
          <span className="hx-turnend__title">{t('next.turnEnd.limitHit') + at}</span>
        </span>
      </div>
    );
  }
  const error = parseErrorText(turn.failure?.detail);
  const compactTimeout = /automatic compaction failed.*timed out/i.test(turn.failure?.detail ?? '');
  // A request that never reached the model is cured by sending it again: «Retry turn» comes first then.
  const retryFirst = compactTimeout || (MODEL_CALL.includes(code) && isRetryable(error.kind));
  const actions = retryFirst ? [...TURN_ACTIONS].reverse() : TURN_ACTIONS;
  const run: Record<TTurnAction, () => Promise<unknown>> = {
    continue: () => handlers.onContinueTurn(turn.id),
    retry: () => handlers.onRetryTurn(turn.id),
  };
  return (
    <div className="hx-turnend" data-kind="failed" role="status">
      <Icon name="circle-alert" size="sm" className="hx-turnend__ic" />
      <span className="hx-turnend__text">
        <span className="hx-turnend__title">{t('next.turnEnd.failed')}</span>
        <span className="hx-turnend__why">
          {action.phase === PENDING.failed ? (
            t('next.turnEnd.actionFailed')
          ) : (
            <ErrorLine
              error={error}
              headline={compactTimeout ? t('next.now.compactTimeout') : failureHeadline(code, error)}
              step={compactTimeout || code === 'agent-exited' ? null : errorStep(error)}
            />
          )}
        </span>
      </span>
      <span className="hx-turnend__acts">
        {actions.map((key, index) => (
          <button
            key={key}
            type="button"
            className="hx-btn"
            data-size="sm"
            data-variant={index === 0 ? undefined : 'ghost'}
            data-busy={(busy && action.key === key) || undefined}
            disabled={busy}
            onClick={() => action.run(key, run[key])}
          >
            <span>{t(ACTION_KEYS[key])}</span>
            <Spinner />
          </button>
        ))}
      </span>
    </div>
  );
};

const StepsLoading = () =>
  useDelayed(true) ? (
    <div className="hx-work__loading" role="status" aria-label={t('next.work.loading')}>
      <Skeleton />
      <Skeleton />
    </div>
  ) : null;

/**
 * The turn's steps cut at the messages the person steered into it: they are messages of the feed, not steps. The
 * work before the first one, the message, the work after it, and so on: `parts` is one longer than `messages`.
 */
export const splitAtMessages = (steps: Entry[]): { parts: Entry[][]; messages: UserEntry[] } => {
  const parts: Entry[][] = [[]];
  const messages: UserEntry[] = [];
  steps.forEach((entry) => {
    if (entry.t === 'user') {
      messages.push(entry);
      parts.push([]);
    } else parts[parts.length - 1].push(entry);
  });
  return { parts, messages };
};

/** A finished call whose pictures all show under the answer (Turn.pictures): its card is not drawn again in the work. */
export const shownBelow = (entry: Entry, drawn: readonly string[]): boolean =>
  entry.t === 'tool' &&
  entry.images !== undefined &&
  entry.images.state === 'done' &&
  entry.images.done.length > 0 &&
  entry.images.done.every((path) => drawn.includes(path));

/**
 * Whether a turn is unfolded before the person folds or unfolds it: every turn in the full density; a turn the person
 * stopped in any, so what the agent thought and wrote up to the stop stays in view under «Остановлено».
 */
export const openByDefault = (item: FeedItem, density: FeedDensity): boolean =>
  density === 'full' ||
  (item.kind === 'turn' &&
    (item.turn.status === 'interrupted' ||
      item.steps?.some((step) => step.t === 'user' && step.clientId !== null && keepsWork(step.clientId)) ===
        true));

interface ITurnViewProps {
  item: TurnItem;
  open: boolean;
  machineName: string;
  handlers: ITurnHandlers;
}

const TurnView = ({ item, open, machineName, handlers }: ITurnViewProps) => {
  const { turn, steps } = item;
  const live = turn.status === 'live' && !item.settled;
  // The messages steered into the turn are messages of the feed, as any: the work is cut where each of them stands.
  const { parts, messages: steered } = splitAtMessages(steps ?? []);
  const worked = parts.flat();
  // A finished turn keeps its dynamic workflows in view under the folded work: they run on after the turn.
  const flows = live ? [] : worked.filter(isWorkflowCall);
  // A finished turn shows what it drew under its answer (Outputs); the work keeps only the cards not shown there.
  const outputs = useContext(OutputsContext);
  const below = outputs.viewUrl ? drawnOf(item) : [];
  const expanded = live || open;
  const seen = useSeen(expanded);
  // Once the turn's page has loaded, what it holds is all there is: a turn whose steps loaded empty has nothing to
  // unfold (no «0 actions» header over a skeleton that never fills), and a partial one is not asked for again.
  const [loaded, setLoaded] = useState(false);
  const syncing = item.settled === true && turn.durationMs === null;
  // The answer is drawn under the work, not in it: a turn whose only step is its answer has no work to unfold.
  const unshown = turn.stepCount - (item.woke ? 1 : 0) - (item.answer ? 1 : 0);
  const hasWork =
    syncing || (live ? (steps?.length ?? 0) > 0 : (unshown > 0 && !loaded) || worked.length > 0);
  const toggle = () => handlers.onToggle(turn.id);
  // Steps load whenever the turn is unfolded without them all: by a tap, or open from the start (the last turn).
  const { onLoadSteps } = handlers;
  const needSteps = expanded && hasWork && !loaded && (steps === null || item.partial === true);
  useEffect(() => {
    if (!needSteps || !onLoadSteps) return;
    let gone = false;
    void onLoadSteps(turn.id).then((ok) => {
      if (ok && !gone) setLoaded(true);
    });
    return () => {
      gone = true;
    };
  }, [needSteps, onLoadSteps, turn.id]);
  let label = '';
  if (!live && !syncing && turn.toolCount === 0)
    label = t('next.work.thought', { time: duration(turn.durationMs ?? 0) });
  else if (!live && !syncing) {
    label = t('next.work.folded', {
      time: duration(turn.durationMs ?? 0),
      actions: plural(turn.toolCount, 'next.work.actions'),
    });
  }
  const folded = syncing ? (
    <div className="hx-work__sync" role="status">
      <div className="hx-work__sync-head">
        <Spinner />
        <span>{t('next.work.syncing')}</span>
      </div>
      {!item.answer && (
        <div className="hx-work__sync-sk" aria-hidden="true">
          <Skeleton />
          <Skeleton />
          <Skeleton />
        </div>
      )}
    </div>
  ) : (
    <button type="button" className="hx-work__head" aria-expanded={expanded} onClick={toggle}>
      <span>{label}</span>
      <Icon name="chevron-right" size="sm" className="hx-work__chev" />
    </button>
  );
  // Each part of the work stands under the message it follows; the last one carries the answer and what ends the turn.
  const headAt = Math.max(
    0,
    parts.findIndex((part) => part.length > 0),
  );
  const work = (part: Entry[] | null, index: number) => {
    const last = index === steered.length;
    const first = index === headAt;
    const shown = first ? hasWork : part !== null && part.length > 0 && expanded;
    if (!shown) return null;
    return (
      <div className="hx-work" data-live={live || undefined} aria-expanded={expanded}>
        {first && !live && folded}
        <div className="hx-work__body">
          <div>
            {seen && (
              <div className="hx-work__inner">
                {part === null ? (
                  <StepsLoading />
                ) : (
                  <Steps
                    steps={
                      live
                        ? part
                        : part.filter((entry) => !isWorkflowCall(entry) && !shownBelow(entry, below))
                    }
                    live={live && last}
                    renderGate={handlers.renderGate}
                  />
                )}
              </div>
            )}
          </div>
        </div>
      </div>
    );
  };
  const ends = (
    <>
      {flows.map((entry) => (
        <WorkflowCard key={entry.id} entry={entry} />
      ))}
      {/* The answer, measured by the feed: a finished one taller than the screen is read from its start (feed.tsx). */}
      {item.answer && (
        <div className="hx-answer" data-final={!live || undefined}>
          {/* With the block «Сделано за ход» a link alone in its paragraph stays a link: its card is at the end. */}
          <LinkCardsInline value={outputs.shown.made}>
            <BigPictures value={outputs.shown.made && outputs.shown.bigShots}>
              <Md md={item.answer.md} />
            </BigPictures>
          </LinkCardsInline>
        </div>
      )}
      <DelegationCards startedAt={turn.startedAt} endedAt={turn.endedAt} />
      <Outputs item={item} />
      {live && !item.asks && (
        <NowBlock
          now={item.now}
          startedAt={turn.startedAt}
          wait={item.wait}
          machineName={machineName}
          steps={seen ? steps : null}
        />
      )}
      <TurnEnd item={item} handlers={handlers} />
      {turn.status === 'done' && item.answer && (
        <TurnActions turnId={turn.id} md={item.answer.md} onFork={handlers.onForkTurn} />
      )}
    </>
  );
  return (
    <>
      <div className="hx-msg" data-kind="turn">
        {turn.author.role && (
          <div className="hx-author">
            <span className="hx-author__name">{t(`next.agent.${turn.author.provider}`)}</span>
            <span className="hx-author__role">{turn.author.role}</span>
          </div>
        )}
        {item.woke && <SubsBlock agents={[item.woke]} />}
        {work(steps === null ? null : parts[0], 0)}
        {steered.length === 0 && ends}
      </div>
      {steered.map((entry, index) => (
        <Fragment key={entry.id}>
          <UserMessage
            text={entry.text}
            attachments={entry.attachments}
            outgoing={null}
            own={entry.clientId !== null}
            steered
            steeredClient={entry.clientId}
            offline={false}
            onRetry={handlers.onRetryMessage}
            onResend={handlers.onResendMessage}
            onDelete={handlers.onDeleteMessage}
          />
          <div className="hx-msg" data-kind="turn">
            {work(parts[index + 1], index + 1)}
            {index === steered.length - 1 && ends}
          </div>
        </Fragment>
      ))}
    </>
  );
};

export default memo(TurnView);
