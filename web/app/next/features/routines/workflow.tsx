import { Fragment, lazy, Suspense, useEffect, useState, type ReactNode } from 'react';
import { Button } from '@/next/ui/button';
import Icon from '@/next/ui/icon';
import { goTo, ROUTE } from '@/next/routes/routes';
import { hubJson } from '@/next/core/net/runtime-json';
import type { IRoutine, IRun, IWorkflow } from './api';
import { dateText, join, modeOf, modelText, restriction, safeHref, tr, triggerOf } from './presentation';

const Markdown = lazy(() => import('@/next/features/chat/markdown'));

export const Source = ({ href, children }: { href?: string; children: ReactNode }) => {
  const url = safeHref(href);
  return url ? (
    <a className="source" href={url} target="_blank" rel="noopener noreferrer">
      {children}
      <Icon name="arrow-up-right" size="sm" />
    </a>
  ) : (
    <span>{children}</span>
  );
};
const guide = {
  link: (href: string, children: ReactNode) => <Source href={href}>{children}</Source>,
  headingId: () => '',
};
export const Text = ({ md }: { md?: string }) =>
  md ? (
    <Suspense fallback={<p>{md}</p>}>
      <Markdown guide={guide} md={md.replace(/([`~]{3,}\s*)html\b/gi, '$1text')} />
    </Suspense>
  ) : null;

export const Datum = ({ label, children }: { label: string; children: ReactNode }) =>
  children !== undefined && children !== null && children !== '' ? (
    <div className="datum">
      <span>{tr(label)}</span>
      <div>{children}</div>
    </div>
  ) : null;
export const Permission = ({ label, children }: { label: string; children: ReactNode }) => (
  <div className="permission">
    <b>{tr(label)}</b>
    <div className="sub">{children}</div>
  </div>
);

interface IInfo {
  r: IRoutine;
  defaultModel: string;
}
export const Chats = ({ r, runs }: { r: IRoutine; runs: IRun[] }) => {
  const ids = new Map<string, string>();
  const sessions = new Map<string, IRun[]>();
  for (const run of runs) {
    if (!run.sessionId) continue;
    const turns = sessions.get(run.sessionId) ?? [];
    turns.push(run);
    sessions.set(run.sessionId, turns);
  }
  for (const run of runs)
    if (run.conversationId && !ids.has(run.conversationId))
      ids.set(run.conversationId, dateText(run.createdAt));
  const owner = r.routine.chatId;
  if (owner && !ids.has(owner)) ids.set(owner, '');
  return (
    <>
      {!ids.size && !sessions.size && <p className="sub">{tr('noChats')}</p>}
      {!!sessions.size && <p className="sub">{tr('sessionNote')}</p>}
      {Array.from(sessions, ([key, turns]) => (
        <details key={key} className="session">
          <summary>{join(tr('session'), dateText(turns[0].createdAt), String(turns.length))}</summary>
          {turns
            .slice()
            .reverse()
            .map((turn) => (
              <article key={turn.id}>
                <small className="sub">
                  {join(dateText(turn.createdAt), turn.actualModel, turn.errorHint)}
                </small>
                <p>
                  {turn.result?.summary || turn.summary || turn.error || turn.workerStatus || turn.status}
                </p>
                {turn.result?.body && <p className="turn-body">{turn.result.body}</p>}
                <button
                  type="button"
                  className="smalllink"
                  onClick={() => goTo({ kind: ROUTE.routines, id: r.id, run: turn.id })}
                >
                  {tr('actions')}
                  <Icon name="arrow-up-right" />
                </button>
              </article>
            ))}
        </details>
      ))}
      {Array.from(ids, ([id, at]) => (
        <button type="button" className="event" key={id} onClick={() => goTo({ kind: ROUTE.chat, id })}>
          <Icon name="message-square" />
          <span className="txt">
            {id === owner ? tr('ownerChat') : modeOf(r) === 'persistent' ? r.name : tr('runChat')}
          </span>
          <span className="tiny">{at}</span>
          <Icon name="arrow-up-right" />
        </button>
      ))}
    </>
  );
};

export const Execution = ({
  r,
  defaultModel,
  runs,
  history,
}: { runs: IRun[]; history: ReactNode } & IInfo) => {
  const mode = modeOf(r);
  const spec = r.routine;
  const w = spec.workflow;
  return (
    <>
      <p className="page-note">{tr('hint.' + mode)}</p>
      <div className="facts">
        <Datum label="mode">{tr('mode.' + mode)}</Datum>
        <Datum label="trigger">{triggerOf(r)}</Datum>
        {r.trigger.schedule && (
          <Datum label="set.schedule">{join(r.trigger.schedule.cron, r.trigger.schedule.tz)}</Datum>
        )}
        {r.enabled && <Datum label="set.next">{r.next?.map((d) => dateText(d)).join(', ')}</Datum>}
        <Datum label="set.ends">{spec.once ? tr('set.once') : spec.until}</Datum>
        <Datum label="executor">{mode === 'script' ? tr('script') : modelText(r, defaultModel, true)}</Datum>
        <Datum label="machine">{r.machineId || spec.machine}</Datum>
        <Datum label="context">{tr('context.' + mode)}</Datum>
        <Datum label="recovery">{w?.onFailure && <Text md={w.onFailure} />}</Datum>
        <Datum label="budget">{spec.budgetUsd ? '$' + spec.budgetUsd : undefined}</Datum>
        {spec.gateJs && (
          <Datum label="gate">
            <pre className="payload">{spec.gateJs}</pre>
          </Datum>
        )}
        {r.state && (
          <Datum label="tab.memory">
            <details>
              <summary>{tr('showData')}</summary>
              <pre className="payload">{r.state}</pre>
            </details>
          </Datum>
        )}
      </div>
      <h2 className="sectionheading">
        {tr(mode === 'script' ? 'reports' : mode === 'persistent' ? 'workChat' : 'chats')}
      </h2>
      {mode === 'script' ? history : <Chats r={r} runs={runs} />}
    </>
  );
};

const Brief = ({ r, defaultModel }: IInfo) => {
  const w = r.routine.workflow;
  const mode = modeOf(r);
  return (
    <>
      <Text md={w?.description} />
      {!!w?.steps?.length && (
        <>
          <div className="path-steps">
            {w.steps.map((step, i) => (
              <Fragment key={i}>
                <span className="node">
                  <Icon
                    name={i === 0 ? 'clock' : i === w.steps.length - 1 ? 'file-text' : 'list-checks'}
                    size="sm"
                  />
                  {step.title}
                </span>
                {i < w.steps.length - 1 && <Icon name="arrow-right" size="sm" />}
              </Fragment>
            ))}
          </div>
          <h2 className="cap">{tr('steps')}</h2>
          {w.steps.map((step, i) => (
            <div className="step-row" key={i}>
              <span className="step-no">{i + 1}</span>
              <div className="txt">
                <strong>{step.title}</strong>
                <Text md={step.detail} />
              </div>
            </div>
          ))}
        </>
      )}
      {w?.format && (
        <>
          <h2 className="cap">{tr('format')}</h2>
          <Text md={w.format} />
        </>
      )}
      {w?.example && (
        <div className="sent">
          <span className="tiny">{tr('example')}</span>
          <Text md={w.example} />
        </div>
      )}
      <Permission label="contextModel">
        {join(tr('mode.' + mode), mode !== 'script' && modelText(r, defaultModel, true))}
      </Permission>
      {w?.onFailure && (
        <Permission label="failure">
          <Text md={w.onFailure} />
        </Permission>
      )}
      {r.promptTemplate && (
        <Permission label="instruction">
          <Text md={r.promptTemplate} />
        </Permission>
      )}
      {!!r.routine.checks?.length && (
        <Permission label="set.checks">
          {r.routine.checks.map((c, i) => (
            <p key={i}>{join(c.label || c.kind, c.value)}</p>
          ))}
        </Permission>
      )}
    </>
  );
};

interface IVerifiedAccess {
  updatedAt: string;
  grants?: IWorkflow['grants'];
  checks: boolean[];
  listen?: IWorkflow['listen'];
  matched?: boolean;
}

// An offline snapshot can describe a grant, but cannot verify it. Use only
// the response that matches both the current revision and the full selector.
export const AccessCheck = ({ r }: { r: IRoutine }) => {
  const [verified, setVerified] = useState<IVerifiedAccess | null>();
  const { id, updatedAt } = r;
  useEffect(() => {
    const ctl = new AbortController();
    void hubJson<IVerifiedAccess>(`/automations/rules/${encodeURIComponent(id)}/access`, {
      signal: ctl.signal,
      cache: 'no-store',
    }).then(
      (result) => {
        if (!ctl.signal.aborted) setVerified(result ?? null);
      },
      () => {
        if (!ctl.signal.aborted) setVerified(null);
      },
    );
    return () => ctl.abort();
  }, [id, updatedAt]);
  const spec = r.routine.workflow;
  const grants = spec?.grants ?? [];
  const listen = spec?.listen;
  const matches =
    verified &&
    updatedAt &&
    verified.updatedAt === updatedAt &&
    verified.checks?.length === grants.length &&
    (verified.grants?.length ?? 0) === grants.length &&
    verified.listen?.connection === listen?.connection &&
    JSON.stringify(verified.listen?.threads) === JSON.stringify(listen?.threads) &&
    JSON.stringify(verified.listen?.types) === JSON.stringify(listen?.types) &&
    grants.every((g, i) => {
      const actual = verified.grants?.[i];
      return (
        actual?.connection === g.connection &&
        JSON.stringify(actual?.tools) === JSON.stringify(g.tools) &&
        JSON.stringify(actual?.resources) === JSON.stringify(g.resources)
      );
    });
  if (!matches || !verified)
    return (
      <p role="status" className="note">
        {tr(verified === undefined ? 'checkingScope' : 'scopeUnknown')}
      </p>
    );
  return (
    <div role="status">
      {listen && (
        <p data-tone={verified.matched === true ? 'good' : 'fail'}>
          {join(listen.connection, tr(verified.matched === true ? 'listenerVerified' : 'listenerMissing'))}
        </p>
      )}
      {grants.map((g, i) => (
        <p key={g.connection} data-tone={verified.checks[i] === true ? 'good' : 'fail'}>
          {join(g.connection, tr(verified.checks[i] === true ? 'grantVerified' : 'grantMissing'))}
        </p>
      ))}
    </div>
  );
};

const Rights = ({ r, restrictions }: { r: IRoutine; restrictions?: string[] }) => {
  const w = r.routine.workflow;
  const listen = w?.listen;
  const delivery = r.routine.delivery;
  const [check, setCheck] = useState(false);
  const [selected, setSelected] = useState(0);
  const [resource, setResource] = useState('');
  const grants = w?.grants ?? [];
  const cases = grants.flatMap((g) => (g.tools ?? []).map((tool) => ({ tool, grant: g })));
  const resources = [...new Set(grants.flatMap((g) => g.resources ?? []))];
  return (
    <>
      {(!!cases.length || !!listen) && (
        <button
          type="button"
          className="kv checkentry"
          aria-expanded={check}
          onClick={() => setCheck(!check)}
        >
          <Icon name="shield-check" />
          {tr('checkRights')}
          <Icon name="chevron-down" size="sm" />
        </button>
      )}
      {check && (
        <div className="testlist">
          <AccessCheck r={r} key={r.id + '/' + r.updatedAt} />
          <p className="note">{tr('checkHint')}</p>
          {resources.length > 0 && (
            <label className="resource">
              {tr('resources')}
              <select value={resource} onChange={(event) => setResource(event.target.value)}>
                <option value="">{tr('allResources')}</option>
                {resources.map((value) => (
                  <option key={value} value={value}>
                    {value}
                  </option>
                ))}
              </select>
            </label>
          )}
          {cases.map(({ tool, grant }, i) => {
            const included = !resource || grant.resources?.includes(resource);
            const label = tr(included ? 'listed' : 'outside');
            const tone = included ? 'good' : 'fail';
            return (
              <Fragment key={i}>
                <button
                  type="button"
                  className="pick-check"
                  aria-pressed={i === selected}
                  onClick={() => setSelected(i)}
                >
                  <span className="txt">{join(grant.connection, tool)}</span>
                  <small data-tone={tone}>{label}</small>
                </button>
                {i === selected && (
                  <div className="review" aria-live="polite">
                    <div className="row" data-tone={tone}>
                      <Icon name={included ? 'circle-check' : 'circle-alert'} />
                      <strong>{label}</strong>
                    </div>
                    <p>{join(grant.connection, tool)}</p>
                    <p className="caption">
                      {tr('resources')} · {grant.resources?.join(', ') || tr('unspecified')}
                    </p>
                  </div>
                )}
              </Fragment>
            );
          })}
        </div>
      )}
      {listen && (
        <div className="grant">
          <div className="row">
            <Icon name="message-square" />
            <strong>{listen.connection}</strong>
          </div>
          <p>{listen.types?.join(', ')}</p>
          <p className="caption">{listen.threads?.join(', ')}</p>
        </div>
      )}
      {grants.map((g, i) => (
        <div className="grant" key={i}>
          <div className="row">
            <Icon name="shield-check" />
            <strong>{g.connection}</strong>
          </div>
          <p>{g.tools?.join(', ')}</p>
          <p className="caption">{g.resources?.join(', ')}</p>
        </div>
      ))}
      {!grants.length && <p className="note">{tr('noGrants')}</p>}
      {!!w?.sources?.length && (
        <div className="grant">
          <div className="row">
            <Icon name="link" />
            <strong>{tr('sources')}</strong>
          </div>
          <div className="filelink">
            {w.sources.map((s, i) => (
              <Source key={i} href={s.url}>
                {s.label || s.url}
              </Source>
            ))}
          </div>
        </div>
      )}
      {!!r.routine.gateConnections?.length && (
        <Permission label="gate">{r.routine.gateConnections.join(', ')}</Permission>
      )}
      <Permission label="set.autonomy">{tr('autonomy.' + (r.routine.autonomy || 'read'))}</Permission>
      {delivery && (
        <Permission label="step.delivery">
          {join(
            tr('when.' + (delivery.when || 'changed')),
            delivery.channels?.map((c) => tr('chan.' + c)).join(', '),
            delivery.file,
          )}
        </Permission>
      )}
      {!!restrictions?.length && (
        <Permission label="restrictions">
          {restrictions.map((s, i) => (
            <p key={i}>{restriction(s)}</p>
          ))}
        </Permission>
      )}
    </>
  );
};

export const Info = ({
  r,
  defaultModel,
  brief,
  swap,
  edit,
  disabled,
  restrictions,
}: IInfo & {
  brief: boolean;
  swap: () => void;
  edit: () => void;
  disabled: boolean;
  restrictions?: string[];
}) => (
  <>
    <p className="page-note">{tr(brief ? 'briefHint' : 'rightsHint')}</p>
    <div className="readblock">
      {brief ? <Brief r={r} defaultModel={defaultModel} /> : <Rights r={r} restrictions={restrictions} />}
    </div>
    <div className="row readfoot">
      <button type="button" className="smalllink" onClick={swap}>
        <Icon name={brief ? 'shield-check' : 'list-checks'} size="sm" />
        {tr(brief ? 'access' : 'brief')}
      </button>
      <Button disabled={disabled} onClick={edit}>
        {tr('edit')}
      </Button>
    </div>
  </>
);
