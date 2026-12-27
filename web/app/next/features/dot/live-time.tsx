import { useWidgetClock } from '@/next/features/widgetkit/clock';
import type { IDotMeeting, IDotResult } from './api';

const minute = 60_000;
const relative = new Intl.RelativeTimeFormat('ru', { numeric: 'auto' });

export function minutesUntil(at: number, current: number) {
  return Math.ceil((at - current) / minute);
}

export function relativeTime(at: number, current: number) {
  const delta = at - current;
  if (delta <= 0 && delta > -minute) return 'только что';
  const minutes = Math.ceil(delta / minute);
  if (Math.abs(minutes) < 60) return relative.format(minutes, 'minute');
  const hours = Math.round(minutes / 60);
  return Math.abs(hours) < 24
    ? relative.format(hours, 'hour')
    : relative.format(Math.round(hours / 24), 'day');
}

export function meetingPhase(meeting: IDotMeeting, current: number) {
  if (current < meeting.startsAt) return 'soon';
  if (!meeting.endsAt) return 'started';
  return current < meeting.endsAt ? 'live' : 'past';
}

export function DotLiveHeading({ result }: { result: IDotResult }) {
  const current = useWidgetClock();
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
