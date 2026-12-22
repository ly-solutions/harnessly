// The live tail of a turn (block «Now»): what the agent last thought, what it does this moment with its command, and
// «✻ Working · 2 min 14 s» that ticks by itself once a second. While the machine does not answer the turn waits for it
// instead of failing, and says so.
import { createContext, useContext, useEffect, useState } from 'react';
import type { Entry, Ms, Now, TurnWait } from '@/next/features/chat/types';
import Md from '@/next/features/chat/md';
import { tailThought } from '@/next/features/chat/now-thought';
import Icon from '@/next/ui/icon';
import { t } from '@/next/i18n';
import { elapsed } from '@/next/i18n/format';

/** The clock, once a second, for this component only: the rest of the feed does not render on the tick. */
const useTick = (on: boolean): Ms => {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!on) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [on]);
  return now;
};

/** The live lines on screen and when one last left: the line under the feed and the turn's own are one line to the eye. */
let linesShown = 0;
let lineGoneAt = 0;
const SAME_LINE_MS = 900;

export const Compacting = createContext(false);

interface INowBlockProps {
  now: Now | null;
  startedAt: Ms;
  wait: TurnWait;
  machineName: string;
  /** The turn's steps over the tail: a thought they show is not repeated (now-thought.ts); null not loaded. */
  steps?: readonly Entry[] | null;
}

const NowBlock = ({ now, startedAt, wait, machineName, steps = null }: INowBlockProps) => {
  const clockNow = useTick(wait === null);
  // It comes in softly; but when it only changes owner (the line under the feed becomes the turn's) it is already there.
  const [continued] = useState(() => linesShown > 0 || Date.now() - lineGoneAt < SAME_LINE_MS);
  useEffect(() => {
    linesShown += 1;
    return () => {
      linesShown -= 1;
      lineGoneAt = Date.now();
    };
  }, []);
  const machineWait = wait === 'machine';
  const compacting = useContext(Compacting);
  const retry = now?.retry;
  const paused = machineWait || compacting || !!retry;
  // The reply the agent writes this moment stands under the step, a few lines of it, not in the one status line.
  const reply = paused || now?.action ? null : (now?.word ?? null);
  let label = now?.action?.summary ?? t(reply ? 'next.now.writing' : 'next.now.starting');
  if (compacting) label = t('next.compaction.live');
  if (retry) {
    const cause =
      retry.reason === 'refused'
        ? t('next.now.refused')
        : retry.reason === 'timeout'
          ? t('next.now.timeout')
          : t('next.now.retrying');
    label = t('next.now.attempt', { cause, attempt: retry.attempt, total: retry.total });
  }
  if (machineWait) label = t('next.now.waitMachineLabel');
  const word = t(
    machineWait ? 'next.now.waitMachine' : compacting && retry ? 'next.compaction.live' : 'next.now.working',
  );
  const command = paused ? null : (now?.action?.command ?? null);
  const thought = paused ? null : tailThought(now?.thought, steps);
  const starting = !paused && !now?.action && !thought && !reply;
  const hasSteps = (steps?.length ?? 0) > 0;
  return (
    <div
      className="hx-now"
      data-wait={machineWait ? 'machine' : undefined}
      data-continued={continued || undefined}
      role="status"
    >
      {!starting && (
        <div className="hx-now__rail" data-connected={hasSteps || undefined}>
          {thought && (
            <div className="hx-now__think">
              <Icon name="lightbulb" size="sm" />
              <div className="hx-think__body">
                <Md md={thought} />
              </div>
            </div>
          )}
          <div className="hx-now__step">
            <span className="hx-now__spin" />
            <span className="hx-now__label">{label}</span>
            {command && <code className="hx-now__detail">{command}</code>}
          </div>
          {reply && <p className="hx-now__reply">{reply}</p>}
        </div>
      )}
      <div className="hx-now__status">
        <span className="hx-now__star">✻</span>
        <span className={starting ? 'hx-now__word hx-now__word--shine' : 'hx-now__word'}>
          {starting ? t('next.now.starting') : word}
        </span>
        <span className="hx-now__time">
          {machineWait
            ? t('next.now.machineSilent', { machine: machineName })
            : elapsed(clockNow - startedAt)}
        </span>
        <span className="hx-now__hint">{t('next.now.stopHint')}</span>
      </div>
    </div>
  );
};

export default NowBlock;
