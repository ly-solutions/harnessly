// One live status under the steps, or under the feed until the turn arrives.
import { createContext, useContext, useEffect, useMemo, useState } from 'react';
import type { Entry, Ms, Now, TurnWait } from '@/next/features/chat/types';
import Md from '@/next/features/chat/md';
import { tailThought } from '@/next/features/chat/now-thought';
import { activityLabel } from '@/next/features/chat/now-activity';
import { t } from '@/next/i18n';
import { elapsed } from '@/next/i18n/format';

/** The clock, once a second, for this component only: the rest of the feed does not render on the tick. */
const useTick = (): Ms => {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);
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
  /** The current turn only. A newer step supersedes an older screen sample. */
  steps?: readonly Entry[] | null;
}

const NowBlock = ({ now, startedAt, wait, machineName, steps = null }: INowBlockProps) => {
  const clockNow = useTick();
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
  const last = useMemo(() => steps?.findLast((entry) => entry.t !== 'think' && entry.t !== 'user'), [steps]);
  let label: string;
  if (machineWait) label = t('next.now.waitMachine', { machine: machineName });
  else if (retry) {
    const cause =
      retry.reason === 'refused'
        ? t('next.now.refused')
        : retry.reason === 'timeout'
          ? t('next.now.timeout')
          : t('next.now.retrying');
    label = t('next.now.attempt', { cause, attempt: retry.attempt, total: retry.total });
  } else if (compacting) label = t('next.compaction.live');
  else label = activityLabel(now, last, startedAt, clockNow);

  // Only the same public progress summary that can appear in the step list.
  // Suppress it when the feed has caught up or a newer operation is visible.
  const thought =
    !machineWait &&
    !retry &&
    !compacting &&
    !now?.phase &&
    !now?.action &&
    !now?.word &&
    now &&
    now.at >= (last?.at ?? 0)
      ? now.thought
      : null;
  const summary = useMemo(() => tailThought(thought, steps), [thought, steps]);
  const liveReply =
    !machineWait &&
    !retry &&
    !compacting &&
    !now?.action &&
    !now?.phase &&
    now?.word &&
    now.at >= startedAt &&
    now.at >= (last?.at ?? 0) &&
    clockNow - now.at < 30_000;
  return (
    <div
      className="hx-now"
      data-wait={machineWait ? 'machine' : undefined}
      data-continued={continued || undefined}
    >
      {summary && (
        <div className="hx-now__think">
          <div className="hx-think__body">
            <Md md={summary} streaming />
          </div>
        </div>
      )}
      {liveReply && <p className="hx-now__reply">{now?.word}</p>}
      <div className="hx-now__status">
        <span className="hx-now__star" aria-hidden="true">
          ✻
        </span>
        <span className="hx-now__word" role="status" title={machineWait ? label : undefined}>
          {label}
        </span>
        {!machineWait && (
          <>
            <span className="hx-now__time">
              {t('next.now.total', { time: elapsed(Math.max(0, clockNow - startedAt)) })}
            </span>
            <span className="hx-now__hint">{t('next.now.stopHint')}</span>
          </>
        )}
      </div>
    </div>
  );
};

export default NowBlock;
