import { useState, type ReactNode } from 'react';
import { Button } from '@/next/ui/button';
import Icon from '@/next/ui/icon';
import { clock, startOfDay } from '@/next/i18n/format';
import { goTo, ROUTE } from '@/next/routes/routes';
import type { IRun } from './api';
import { dateText, join, marks, providerName, runKind, tr } from './presentation';
import { Datum, Source, Text } from './workflow';

const duration = (run: IRun) => {
  if (!run.finishedAt) return '';
  const ms = Date.parse(run.finishedAt) - Date.parse(run.dispatchedAt || run.createdAt);
  return Number.isFinite(ms) && ms >= 0
    ? ms < 1000
      ? tr('ms', { n: ms })
      : tr('seconds', { n: Math.round(ms / 100) / 10 })
    : '';
};
const stepTime = (run: IRun, iso?: string) => {
  if (!iso) return '';
  const at = Date.parse(iso);
  if (!Number.isFinite(at)) return '';
  return startOfDay(at) === startOfDay(Date.parse(run.createdAt)) ? clock(at) : dateText(iso);
};

const actual = (run: IRun) => {
  const provider = run.actualProvider;
  return join(
    provider && Object.hasOwn(providerName, provider)
      ? providerName[provider as keyof typeof providerName]
      : provider,
    run.actualModel || run.result?.model,
  );
};
const artifactKind = (kind: string) => {
  const label = tr('art.' + kind);
  return label === 'next.routines.art.' + kind ? kind : label;
};
const summary = (run: IRun) => {
  const hint = run.errorHint || run.result?.error || run.error;
  const text = run.result?.summary || run.summary;
  return run.outcome === 'failed' || runKind(run) === 'review' ? hint || text : text || hint;
};
const Mark = ({ kind }: { kind: ReturnType<typeof runKind> }) => (
  <span data-tone={marks[kind][2]}>
    <Icon name={marks[kind][1]} />
  </span>
);

export const History = ({
  runs,
  inspect,
  script,
}: {
  runs: IRun[];
  inspect: (id: string) => void;
  script: boolean;
}) => (
  <>
    {!runs.length && <p className="sub">{tr('noRuns')}</p>}
    {runs.map((run) => {
      const kind = runKind(run);
      const label = summary(run);
      return (
        <button type="button" className="event" key={run.id} onClick={() => inspect(run.id)}>
          <Mark kind={kind} />
          <span className="txt">
            <span className="title">{label || tr(kind)}</span>
            <span className="sub">
              {join(
                !!label && tr(kind),
                actual(run) || (script ? tr('script') : ''),
                duration(run),
                run.retryAt && tr('retryAt', { at: dateText(run.retryAt) }),
              )}
            </span>
          </span>
          <time className="tiny" title={dateText(run.createdAt)} dateTime={run.createdAt}>
            {dateText(run.createdAt, true)}
          </time>
          <Icon name="chevron-right" className="quiet" />
        </button>
      );
    })}
  </>
);

const Flow = ({
  kind = 'ok',
  label,
  children,
}: {
  kind?: ReturnType<typeof runKind>;
  label: string;
  children?: ReactNode;
}) => (
  <div className="flow">
    <Mark kind={kind} />
    <div className="txt">
      <b>{label}</b>
      {children && <p className="sub">{children}</p>}
    </div>
  </div>
);

export const Report = ({ run, script, retry }: { run: IRun; script: boolean; retry?: ReactNode }) => {
  const [expanded, setExpanded] = useState(false);
  const [raw, setRaw] = useState(false);
  const kind = runKind(run);
  const result = run.result;
  const id = run.conversationId;
  const check = script || (!id && !actual(run) && (kind === 'skipped' || kind === 'quiet'));
  const error = join(run.errorCode, run.errorHint, run.error || result?.error);
  const artifacts = result?.artifacts ?? [];
  return (
    <>
      <Flow label={tr(result?.manual ? 'step.manual' : 'trigger')}>{dateText(run.createdAt)}</Flow>
      {Array.isArray(run.fallbackTrail) &&
        run.fallbackTrail.map((step, i) => (
          <Flow key={i} kind="skipped" label={join(step.provider, step.model)}>
            {step.reason === 'no_eligible_machine' ? tr('noEligible') : join(step.outcome, step.reason)}
          </Flow>
        ))}
      {(run.dispatchedAt || actual(run)) && (
        <Flow label={actual(run) || tr(check ? 'script' : 'executor')}>
          {stepTime(run, run.dispatchedAt)}
        </Flow>
      )}
      {result?.checks?.map((c, i) => (
        <Flow key={i} kind={c.ok ? 'ok' : 'failed'} label={c.label}>
          {c.out}
        </Flow>
      ))}
      <Flow kind={kind} label={tr(kind)}>
        {error ||
          (run.workerStatus === 'awaiting_delivery'
            ? tr('awaitingDelivery')
            : join(stepTime(run, run.finishedAt), duration(run)))}
      </Flow>
      {run.retryAt && <Flow kind="queued" label={tr('retryAt', { at: dateText(run.retryAt) })} />}
      {!!result?.delivered?.length && <Flow label={tr('step.delivery')}>{result.delivered.join(', ')}</Flow>}
      {(result || summary(run) || run.attempts !== undefined || check) && (
        <div className="receipt">
          <button
            type="button"
            className="report-link row"
            aria-expanded={expanded}
            onClick={() => setExpanded(!expanded)}
          >
            <span className="glyph">
              <Icon name="file-text" />
            </span>
            <span className="txt">
              <span className="title">{tr(check ? 'report' : 'result')}</span>
            </span>
            <Icon className="quiet" name="chevron-down" />
          </button>
          <div className="outcome">
            <Text md={result?.summary || run.summary} />
          </div>
          {expanded && (
            <div className="paper">
              <Datum label="status">{tr(kind)}</Datum>
              <Datum label="worker">{run.workerStatus}</Datum>
              <Datum label="attempts">{run.attempts}</Datum>
              <Datum label="finished">{dateText(run.finishedAt)}</Datum>
              <Datum label="machine">{run.machineId}</Datum>
              <Datum label="set.model">{actual(run)}</Datum>
              <Datum label="cost">
                {run.costMicros === undefined ? undefined : '$' + run.costMicros / 1000000}
              </Datum>
              <Text md={result?.body} />
              {result && (
                <>
                  <button
                    type="button"
                    className="smalllink"
                    aria-expanded={raw}
                    onClick={() => setRaw(!raw)}
                  >
                    <Icon name="code-xml" />
                    {tr(raw ? 'hideData' : 'showData')}
                  </button>
                  {raw && <pre className="payload">{JSON.stringify(result, null, 2)}</pre>}
                </>
              )}
            </div>
          )}
        </div>
      )}
      {artifacts.map((a, i) => (
        <div className="permission" key={i}>
          <Source href={a.url}>{a.title || a.url || a.kind}</Source>
          <div className="sub">{join(artifactKind(a.kind), a.meta)}</div>
        </div>
      ))}
      <div className="row foot">
        {id && (
          <Button onClick={() => goTo({ kind: ROUTE.chat, id })}>
            {tr('runChat')} <Icon name="arrow-up-right" size="sm" />
          </Button>
        )}
        {retry}
      </div>
    </>
  );
};
