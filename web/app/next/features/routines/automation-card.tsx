import type { MachineId } from '@/next/protocol/v2';
import { goTo, ROUTE, routePath } from '@/next/routes/routes';
import { Button } from '@/next/ui/button';
import Icon from '@/next/ui/icon';
import { useRoutines, type IRoutinesList } from './api';
import {
  dateText,
  glyph,
  join,
  modeOf,
  modelText,
  runKind,
  scopeOf,
  statusOf,
  summaryOf,
  tr,
} from './presentation';
import ReplyConsent from './reply-consent';
import { Permission } from './workflow';

interface ICardProps {
  machine: MachineId;
  id: string;
  snapshot?: IRoutinesList;
}
const Contents = ({ machine, id }: ICardProps) => {
  const { state, connection, reload } = useRoutines(machine);
  const list = state.k === 'ready' ? state.v : null;
  if (!list)
    return (
      <div className="blank">
        <b>{tr(state.k === 'loading' ? 'loading' : state.k === 'failed' ? 'offTitle' : 'missing')}</b>
        {state.k !== 'loading' && <Button onClick={reload}>{tr('retry')}</Button>}
      </div>
    );
  return (
    <Snapshot
      machine={machine}
      id={id}
      list={list}
      offline={connection === 'offline'}
      checking={connection === 'checking'}
    />
  );
};
const Snapshot = ({
  machine,
  id,
  list,
  offline,
  checking,
}: {
  machine: MachineId;
  id: string;
  list: IRoutinesList;
  offline?: boolean;
  checking?: boolean;
}) => {
  const r = list.routines.find((item) => item.id === id);
  if (!r) return <p>{tr('missing')}</p>;
  const last = r.last?.[0];
  const route = { kind: ROUTE.routines, id } as const;
  return (
    <>
      <span className="sub">{tr('singular')}</span>
      <div className="row">
        <Icon name={glyph(r)} />
        <h2>{r.name}</h2>
      </div>
      <p className="preview">{summaryOf(r)}</p>
      <p className="tiny" data-tone={statusOf(r).tone}>
        {offline ? tr('offline') : statusOf(r).text}
      </p>
      <Permission label="access">{scopeOf(r)}</Permission>
      {modeOf(r) !== 'script' && (
        <Permission label="set.model">{modelText(r, list?.defaultModel || '')}</Permission>
      )}
      <Permission label="latest">
        {last ? join(tr(runKind(last)), dateText(last.at)) : tr('noRuns')}
      </Permission>
      <ReplyConsent machine={machine} r={r} disabled={offline || checking} />
      <a
        className="hx-btn"
        data-variant="primary"
        href={routePath(route)}
        onClick={(e) => {
          if (e.metaKey || e.ctrlKey || e.altKey || e.shiftKey || e.button !== 0) return;
          e.preventDefault();
          goTo(route);
        }}
      >
        {tr('openCard')}
        <Icon name="arrow-up-right" />
      </a>
    </>
  );
};
export const AutomationCard = (props: ICardProps) => (
  <div className="hx-automation inspector">
    {props.snapshot ? (
      <Snapshot machine={props.machine} id={props.id} list={props.snapshot} />
    ) : (
      <Contents key={props.machine} {...props} />
    )}
  </div>
);
