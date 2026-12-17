import { useEffect, useRef, useState } from 'react';
import { hubJson, postJson } from '@/next/core/net/runtime-json';
import Modal from '@/next/features/shell/modal';
import type { MachineId } from '@/next/protocol/v2';
import { useMachine } from '@/next/stores/machines';
import { Button } from '@/next/ui/button';
import Icon from '@/next/ui/icon';
import type { IRoutine, IRoutinesList } from './api';
import { modelText, tr } from './presentation';
import { Datum, Permission } from './workflow';

interface IConsent {
  approved: boolean;
  available: boolean;
  revision: string;
  updatedAt: string;
  connection: string;
  thread: string;
  reason?: string;
}
interface IProps {
  machine: MachineId;
  r: IRoutine;
  disabled?: boolean;
}
type TState =
  | 'loading'
  | 'unavailable'
  | 'changed'
  | 'failed'
  | { consent: IConsent; owner: IRoutine; defaultModel: string };

const path = (id: string) => `/automations/rules/${encodeURIComponent(id)}/reply-consent` as const;
const changedEvent = 'hx-automation-consent-changed';
const matches = (state: IConsent, r: IRoutine) => {
  const listen = r.routine.workflow?.listen;
  return (
    state?.available === true &&
    typeof state.approved === 'boolean' &&
    typeof state.revision === 'string' &&
    !!state.revision.trim() &&
    !!r.updatedAt &&
    state.updatedAt === r.updatedAt &&
    !!listen?.connection &&
    listen.connection === state.connection &&
    listen.threads?.length === 1 &&
    !!state.thread &&
    state.thread === listen.threads[0]
  );
};

// Runtime records and saved chat snapshots are display hints only. Compare the
// scope with the owner's record and use only the latter in the approval dialog.
const scope = (r: IRoutine) =>
  JSON.stringify(
    [
      r.name,
      r.promptTemplate,
      r.model,
      r.routine.modelChain,
      r.routine.autonomy,
      r.routine.workflow,
      r.routine.gateConnections,
      r.routine.gateJs,
    ],
    (_key, value: unknown) =>
      value && typeof value === 'object' && !Array.isArray(value)
        ? Object.fromEntries(Object.entries(value).sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)))
        : value,
  );

const read = async (r: IRoutine, signal: AbortSignal): Promise<TState> => {
  const options = { cache: 'no-store', signal } as const;
  const consent = await hubJson<IConsent>(path(r.id), options);
  if (!consent?.available) return 'unavailable';
  if (!matches(consent, r)) return 'changed';
  const list = await hubJson<IRoutinesList>('/automations/routines', options);
  const owner = list.routines.find((rule) => rule.id === r.id);
  if (!owner || !matches(consent, owner) || scope(owner) !== scope(r)) return 'changed';
  return { consent, owner, defaultModel: list.defaultModel };
};

const Boundaries = ({ owner, defaultModel, consent }: Exclude<TState, string>) => {
  const workflow = owner.routine.workflow!;
  const sources = workflow.sources ?? [];
  const grants = workflow.grants ?? [];
  return (
    <>
      <p className="reply-limit">{tr('reply.limit')}</p>
      <div className="facts">
        <Datum label="reply.connection">
          <bdi>{consent.connection}</bdi>
        </Datum>
        <Datum label="reply.group">
          <bdi>{consent.thread}</bdi>
        </Datum>
        <Datum label="set.model">{modelText(owner, defaultModel, true)}</Datum>
      </div>
      <Permission label="sources">
        {!sources.length && !grants.length && !owner.routine.gateConnections?.length && tr('reply.noSources')}
        {sources.map((s, i) => (
          <div key={i}>
            <bdi>{s.label}</bdi> · <bdi>{s.url}</bdi>
          </div>
        ))}
        {grants.map((g, i) => (
          <div key={i}>
            <bdi>{g.connection}</bdi> · <bdi>{g.tools?.join(', ')}</bdi> ·{' '}
            <bdi>{g.resources?.join(', ')}</bdi>
          </div>
        ))}
        {owner.routine.gateConnections?.length ? <div>{owner.routine.gateConnections.join(', ')}</div> : null}
      </Permission>
      <Permission label="set.what">
        <div className="reply-copy">{workflow.description}</div>
      </Permission>
      {owner.promptTemplate && (
        <Permission label="instruction">
          <div className="reply-copy">{owner.promptTemplate}</div>
        </Permission>
      )}
    </>
  );
};

const Control = ({ r, disabled }: Pick<IProps, 'r' | 'disabled'>) => {
  const [state, setState] = useState<TState>('loading');
  const [review, setReview] = useState<IConsent | null>(null);
  const [saving, setSaving] = useState(false);
  const [tick, setTick] = useState(0);
  const request = useRef<AbortController | null>(null);
  const writing = useRef(false);
  useEffect(() => () => request.current?.abort(), []);
  useEffect(() => {
    if (disabled) return;
    const refresh = () => {
      if (writing.current || navigator.onLine === false) return;
      request.current?.abort();
      const ctl = new AbortController();
      request.current = ctl;
      void read(r, ctl.signal).then(
        (result) => {
          if (ctl.signal.aborted) return;
          setState(result);
          setReview((prev) =>
            prev &&
            typeof result === 'object' &&
            prev.revision === result.consent.revision &&
            prev.approved === result.consent.approved
              ? prev
              : null,
          );
        },
        () => {
          if (ctl.signal.aborted) return;
          setState('unavailable');
          setReview(null);
        },
      );
    };
    const changed = (e: Event) => {
      if ((e as CustomEvent).detail === r.id) refresh();
    };
    refresh();
    window.addEventListener('focus', refresh);

    window.addEventListener(changedEvent, changed);
    return () => {
      if (!writing.current) request.current?.abort();
      window.removeEventListener('focus', refresh);

      window.removeEventListener(changedEvent, changed);
    };
  }, [r, disabled, tick]);

  const ready =
    !disabled && typeof state === 'object' && matches(state.consent, r) && scope(state.owner) === scope(r)
      ? state
      : null;
  const approved = ready?.consent.approved === true;
  const save = async () => {
    if (
      writing.current ||
      !ready ||
      !review ||
      review.revision !== ready.consent.revision ||
      review.approved !== approved ||
      navigator.onLine === false
    )
      return;
    writing.current = true;
    request.current?.abort();
    const ctl = new AbortController();
    request.current = ctl;
    setSaving(true);
    try {
      const next = await hubJson<IConsent>(path(r.id), {
        ...postJson({ approved: !approved, revision: review.revision }),
        signal: ctl.signal,
        cache: 'no-store',
      });
      if (ctl.signal.aborted) return;
      if (!matches(next, r) || next.revision !== review.revision || next.approved !== !approved) {
        setState('changed');
        return;
      }
      setState({ ...ready, consent: next });
      window.dispatchEvent(new CustomEvent(changedEvent, { detail: r.id }));
    } catch {
      if (!ctl.signal.aborted) setState('failed');
    } finally {
      if (!ctl.signal.aborted) {
        writing.current = false;
        setSaving(false);
        setReview(null);
      }
    }
  };
  const status = disabled
    ? 'unavailable'
    : saving
      ? 'saving'
      : ready
        ? approved
          ? 'approved'
          : 'drafts'
        : typeof state === 'string'
          ? state
          : 'changed';
  return (
    <section className="reply-consent">
      <div className="row">
        <Icon name="shield-check" />
        <b>{tr('reply.title')}</b>
      </div>
      {ready && (
        <div className="tiny">
          <bdi>{ready.consent.connection}</bdi> · <bdi>{ready.consent.thread}</bdi>
        </div>
      )}
      <p className="sub" role="status">
        {tr('reply.' + status)}
      </p>
      <div className="row">
        <Button size="sm" disabled={!ready || saving} onClick={() => setReview(ready?.consent ?? null)}>
          {tr(approved ? 'reply.revoke' : 'reply.enable')}
        </Button>
        {!disabled && !ready && state !== 'loading' && (
          <Button size="sm" variant="ghost" onClick={() => setTick((n) => n + 1)}>
            {tr('retry')}
          </Button>
        )}
      </div>
      <Modal
        open={!!review && !!ready}
        onClose={() => {
          if (!saving) setReview(null);
        }}
        boxClass="hx-automation modal reply-review"
        title={tr(approved ? 'reply.revokeTitle' : 'reply.enableTitle')}
        lead={ready?.owner.name}
      >
        {ready && <Boundaries {...ready} />}
        <p className="reply-impact">{tr(approved ? 'reply.stop' : 'reply.impact')}</p>
        <div className="row foot">
          <Button disabled={saving} onClick={() => setReview(null)}>
            {tr('cancel')}
          </Button>
          <Button
            variant={approved ? 'danger' : 'primary'}
            disabled={!ready || saving}
            busy={saving}
            onClick={() => void save()}
          >
            {tr(approved ? 'reply.revoke' : 'reply.confirm')}
          </Button>
        </div>
      </Modal>
    </section>
  );
};

const ReplyConsent = ({ r, machine, disabled }: IProps) => {
  if (r.routine.autonomy !== 'act' || !r.routine.workflow?.listen) return null;
  return <OwnerControl r={r} machine={machine} disabled={disabled} />;
};
const OwnerControl = ({ r, machine, disabled }: IProps) => {
  const view = useMachine(machine);
  const [online, setOnline] = useState(() => typeof navigator === 'undefined' || navigator.onLine !== false);
  useEffect(() => {
    const connect = () => setOnline(true);
    const disconnect = () => setOnline(false);
    window.addEventListener('online', connect);
    window.addEventListener('offline', disconnect);
    return () => {
      window.removeEventListener('online', connect);
      window.removeEventListener('offline', disconnect);
    };
  }, []);
  const blocked =
    !online || !!disabled || machine === 'local' || !machine || !view || view.machine.mine === false;
  return <Control key={JSON.stringify([machine, r.id, r.updatedAt, blocked])} r={r} disabled={blocked} />;
};
export default ReplyConsent;
