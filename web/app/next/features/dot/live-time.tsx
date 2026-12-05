import { createContext, useContext, useSyncExternalStore } from 'react';
import type { IDotMeeting, IDotResult } from './api';

const listeners = new Set<() => void>();
let now = Date.now();
let timer: number | undefined;

function tick() {
  now = Date.now();
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  if (timer === undefined) {
    tick();
    timer = window.setInterval(tick, 15_000);
    document.addEventListener('visibilitychange', tick);
  }
  return () => {
    listeners.delete(listener);
    if (!listeners.size) {
      window.clearInterval(timer);
      timer = undefined;
      document.removeEventListener('visibilitychange', tick);
    }
  };
}

export const VirtualDotTime = createContext<number | undefined>(undefined);

const subscribeVirtual = () => () => {};

export function useDotClock() {
  const virtual = useContext(VirtualDotTime);
  return useSyncExternalStore(virtual === undefined ? subscribe : subscribeVirtual, () => virtual ?? now);
}

const minute = 60_000;
const relative = new Intl.RelativeTimeFormat('ru', { numeric: 'auto' });

export function minutesUntil(at: number, current: number) {
  return Math.ceil((at - current) / minute);
}

export function relativeTime(at: number, current: number) {
  const delta = at - current;
  if (delta <= 0 && delta > -minute) return 'только что';
  return relative.format(Math.ceil(delta / minute), 'minute');
}

export function meetingPhase(meeting: IDotMeeting, current: number) {
  if (current < meeting.startsAt) return 'soon';
  if (!meeting.endsAt) return 'started';
  return current < meeting.endsAt ? 'live' : 'past';
}

export function DotLiveHeading({ result }: { result: IDotResult }) {
  const current = useDotClock();
  const meeting = result.kind === 'meeting' ? result.meeting : undefined;
  if (meeting) {
    const phase = meetingPhase(meeting, current);
    const subject = meeting.subject ? `созвон с ${meeting.subject}` : 'встреча';
    const name = meeting.subject ? `Созвон с ${meeting.subject}` : 'Встреча';
    if (phase === 'past')
      return (
        <strong>
          {name} {meeting.subject ? 'закончился' : 'закончилась'}.
        </strong>
      );
    if (phase === 'started')
      return (
        <strong>
          {name} {meeting.subject ? 'начался' : 'началась'}.
        </strong>
      );
    if (phase === 'live') return <strong>Идёт {subject}.</strong>;
    const time = relativeTime(meeting.startsAt, current);
    return (
      <strong>
        {time[0].toUpperCase() + time.slice(1)} — {subject}.
      </strong>
    );
  }
  if (result.relativeAt) return <strong>{relativeTime(result.relativeAt, current)}</strong>;
  return null;
}
