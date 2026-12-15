import { useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { plural } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';
import { goTo, ROUTE } from '@/next/routes/routes';
import { startAutomationChat } from '@/next/stores/automation-intent';
import { Button, RoundButton } from '@/next/ui/button';
import Icon from '@/next/ui/icon';
import { LaunchPending, LaunchFailed } from '@/next/ui/launch-window';
import AppLaunch from '@/next/ui/app-launch';
import { toast } from '@/next/ui/toast';
import Tooltip from '@/next/ui/tooltip';
import Modal from '@/next/features/shell/modal';
import { runRoutine, useRoutines, useRunHistory, type IRoutine, type IRoutinesList } from './api';
import { History, Report } from './history';
import ReplyConsent from './reply-consent';
import ModelPicker from './model-picker';
import {
  dateText,
  glyph,
  join,
  marks,
  modeOf,
  modelsOf,
  modelText,
  runKind,
  scopeOf,
  statusOf,
  summaryOf,
  tr,
  triggerOf,
} from './presentation';
import { Chats, Execution, Info } from './workflow';

interface IPageProps {
  machine: MachineId;
  id?: string;
  run?: string;
  onOpenDrawer: () => void;
}

const openRoutine = (id?: string, run?: string, replace = false) =>
  goTo({ kind: ROUTE.routines, id, run }, { replace });
const openChat = (id: string) => goTo({ kind: ROUTE.chat, id });
const Glyph = ({ r }: { r: IRoutine }) => (
  <span className="glyph">
    <Icon name={glyph(r)} />
  </span>
);

const Row = ({ r, offline }: { r: IRoutine; offline: boolean }) => {
  const status = statusOf(r);
  const dots = (r.last ?? []).slice(0, 12);
  const chat = modeOf(r) !== 'script' && r.routine.chatId;
  const [tip, setTip] = useState('');
  return (
    <div className="item">
      <button type="button" className="open" onClick={() => openRoutine(r.id)}>
        <Glyph r={r} />
        <span className="txt">
          <span className="title">{r.name}</span>
          <span className="line" data-tone={status.tone}>
            {status.icon && <Icon name={status.icon} />}
            {status.listening && !offline && <span className="spot" />}
            <span>{offline && status.listening ? tr('offline') : status.text}</span>
          </span>
        </span>
      </button>
      <Tooltip label={tip || tr('runs')}>
        <button
          type="button"
          className="bars"
          aria-label={join(tr('runs'), r.name)}
          onPointerLeave={() => setTip('')}
          onClick={(e) => openRoutine(r.id, (e.target as HTMLElement).dataset.run)}
        >
          <span className="sticks">
            {dots
              .slice()
              .reverse()
              .map((d) => (
                <i
                  className="stick"
                  key={d.id}
                  data-run={d.id}
                  data-s={marks[runKind(d)][0]}
                  onPointerEnter={() => setTip(join(dateText(d.at), tr(runKind(d))))}
                />
              ))}
          </span>
          <span className="time">{dateText(dots[0]?.at, true) || '—'}</span>
        </button>
      </Tooltip>
      <RoundButton
        variant="ghost"
        label={join(tr(chat ? 'ownerChat' : 'runs'), r.name)}
        icon={chat ? 'message-square' : 'history'}
        onClick={() => (chat ? openChat(chat) : openRoutine(r.id))}
      />
    </div>
  );
};

const Legend = ({ active }: { active: boolean }) => (
  <footer className="guide" aria-label={tr('legend')}>
    <div className="legend">
      {(['ok', 'skipped', 'review', 'failed', 'running'] as const).map((kind) =>
        kind === 'running' && !active ? null : (
          <span key={kind}>
            <i className="stick" data-s={marks[kind][0]} />
            {tr('legend.' + kind)}
          </span>
        ),
      )}
      <span className="right">{tr('newRight')}</span>
    </div>
  </footer>
);

type TSection = 'execution' | 'order' | 'rights' | 'brief' | 'chats';
interface IDetail extends IPageProps {
  r: IRoutine;
  list: IRoutinesList;
  disabled: boolean;
  reload: () => void;
  warning: ReactNode;
}
const Detail = ({ machine, r, list, run, disabled, reload, warning }: IDetail) => {
  const [section, setSection] = useState<TSection | null>(null);
  const scroll = useRef(0);
  const [confirm, setConfirm] = useState(false);
  const [posting, setPosting] = useState(false);
  const [problem, setProblem] = useState('');
  const [pending, setPending] = useState<string>();
  const heading = useRef<HTMLHeadingElement>(null);
  const history = useRunHistory(machine, r.id, list);
  const runs = history?.runs ?? [];
  // Base UI owns the exit and unmount. Clearing the route should only
  // close the popup. Keep its selection stable until the next open.
  const dialog = confirm || run;
  const [shown, setShown] = useState(dialog);
  if (dialog && dialog !== shown) setShown(dialog);
  const showingConfirmation = shown === true;
  const current = runs.find((x) => x.id === shown);
  const latest = runs[0];
  const status = statusOf(r, latest);
  const mode = modeOf(r);
  const script = mode === 'script';
  const waiting = !!pending && !runs.some((x) => x.id === pending);
  const eventOnly = !!r.routine.workflow?.listen;
  const blocked =
    eventOnly ||
    disabled ||
    !r.enabled ||
    status.busy ||
    status.review ||
    posting ||
    waiting ||
    !history ||
    history.failed;
  const action = tr(
    !r.enabled
      ? 'paused'
      : status.review
        ? 'blocked'
        : eventOnly
          ? 'eventOnly'
          : status.busy || waiting
            ? 'running'
            : status.issue
              ? 'repeat'
              : mode === 'persistent'
                ? 'checkNow'
                : 'runNow',
  );
  const edit = () => startAutomationChat({ id: r.id, name: r.name });
  const back = () => setSection(null);
  const showConfirmation = () => {
    setProblem('');
    setConfirm(true);
  };
  const close = () => {
    setConfirm(false);
    if (run) openRoutine(r.id, undefined, true);
  };
  const execute = async () => {
    if (blocked) return;
    setPosting(true);
    try {
      const result = await runRoutine(machine, r.id);
      if (result.queued) setPending(result.runId);
      toast(join(tr(result.queued ? 'queued' : 'notQueued'), !result.queued && result.reason));
      close();
    } catch (e) {
      setProblem(String((e as Error)?.message ?? e));
    } finally {
      setPosting(false);
      reload();
    }
  };
  useLayoutEffect(() => {
    const el = heading.current;
    el?.focus({ preventScroll: true });
    const scroller = el?.closest('.surface');
    if (scroller) scroller.scrollTop = section ? 0 : scroll.current;
  }, [section]);
  const historyView = !history ? (
    <p className="sub">{tr('loading')}</p>
  ) : (
    <>
      {history.failed && <Button onClick={reload}>{tr('retryHistory')}</Button>}
      {(!history.failed || !!runs.length) && (
        <History runs={runs} script={script} inspect={(id) => openRoutine(r.id, id)} />
      )}
    </>
  );
  const primary = modelsOf(r)[0];
  const steps = r.routine.workflow?.steps?.length ?? 0;
  const chatId =
    mode === 'persistent' &&
    (runs.find((x) => x.conversationId)?.conversationId ||
      (r.routine.context === 'continue' && r.routine.chatId));
  const entry = (page: TSection, label: string, value: string) => (
    <Tooltip label={tr(page + 'Tip')}>
      <button
        type="button"
        className="kv"
        disabled={page === 'order' && disabled}
        onClick={(e) => {
          scroll.current = e.currentTarget.closest('.surface')?.scrollTop ?? 0;
          setSection(page);
        }}
      >
        <span className="key">{tr(label)}</span>
        {page === 'order' && primary && (
          <i className="hx-agent" data-agent={primary.provider} aria-hidden="true" />
        )}
        <span className="value">{value}</span>
        <Icon name={page === 'rights' ? 'shield-check' : 'chevron-right'} />
      </button>
    </Tooltip>
  );
  return (
    <div className="wrap narrow">
      <button type="button" className="back" onClick={() => (section ? back() : openRoutine())}>
        <Icon name="arrow-left" size="sm" />
        {section ? r.name : tr('title')}
      </button>
      {section ? (
        <div className="section-page">
          <h1 ref={heading} tabIndex={-1}>
            {tr(section)}
          </h1>
          {warning}
          {section === 'execution' && (
            <Execution r={r} defaultModel={list.defaultModel} runs={runs} history={historyView} />
          )}
          {section === 'order' && (
            <ModelPicker
              machine={machine}
              r={r}
              list={list}
              disabled={disabled}
              back={back}
              reload={reload}
            />
          )}
          {(section === 'brief' || section === 'rights') && (
            <Info
              brief={section === 'brief'}
              r={r}
              defaultModel={list.defaultModel}
              restrictions={list.capabilities?.restrictions}
              disabled={disabled}
              edit={edit}
              swap={() => setSection(section === 'brief' ? 'rights' : 'brief')}
            />
          )}
          {section === 'chats' && (
            <>
              <p className="page-note">{tr('chatsHint')}</p>
              {!history || history.failed ? historyView : <Chats r={r} runs={runs} />}
            </>
          )}
        </div>
      ) : (
        <>
          <div className="hero">
            <Glyph r={r} />
            <div>
              <h1 ref={heading} tabIndex={-1}>
                {r.name}
              </h1>
              <div className="line">{triggerOf(r)}</div>
            </div>
          </div>
          {status.issue && (
            <div className="alert" data-tone={status.tone}>
              <Icon name={status.icon} />
              <div>
                <b>{status.text}</b>
                <p>
                  {status.review
                    ? tr('reviewHint')
                    : latest?.errorHint ||
                      latest?.error ||
                      latest?.result?.error ||
                      latest?.result?.summary ||
                      latest?.summary}
                </p>
              </div>
            </div>
          )}
          {warning}
          <p className="helptext preview">{summaryOf(r)}</p>
          <div className="actions">
            <Tooltip label={tr('editTip')}>
              <Button variant="primary" icon="square-pen" disabled={disabled} onClick={edit}>
                {tr('edit')}
              </Button>
            </Tooltip>
            <Button icon={status.issue ? 'rotate-cw' : 'play'} disabled={blocked} onClick={showConfirmation}>
              {action}
            </Button>
          </div>
          <ReplyConsent machine={machine} r={r} disabled={disabled} />
          <div className="overview">
            {entry('execution', 'execution', tr('mode.' + mode))}
            {!script && entry('order', 'set.model', modelText(r, list.defaultModel))}
            {entry('rights', 'access', scopeOf(r))}
            {entry(
              'brief',
              'brief',
              join(
                steps > 0 && plural(steps, 'next.routines.countSteps'),
                !!r.routine.workflow?.format && tr('format'),
                tr('instruction'),
              ),
            )}
          </div>
          <div className="row between activity">
            <h2>{tr('activity')}</h2>
            {!script && (
              <button
                type="button"
                className="link sub"
                onClick={(e) => {
                  scroll.current = e.currentTarget.closest('.surface')?.scrollTop ?? 0;
                  if (chatId) openChat(chatId);
                  else setSection('chats');
                }}
              >
                {tr(chatId ? 'openChat' : 'allChats')}
              </button>
            )}
          </div>
          {historyView}
        </>
      )}
      <Modal
        open={!!dialog}
        onClose={() => {
          if (!posting) close();
        }}
        boxClass="hx-automation modal"
        title={showingConfirmation ? action + '?' : tr('actions')}
        lead={r.name}
      >
        {showingConfirmation ? (
          <>
            <p>{tr('confirm')}</p>
            {problem && (
              <div className="alert" role="alert" data-tone="fail">
                {problem}
              </div>
            )}
            <div className="row foot">
              <Button disabled={posting} onClick={close}>
                {tr('cancel')}
              </Button>
              <Button variant="primary" busy={posting} disabled={blocked} onClick={() => void execute()}>
                {action}
              </Button>
            </div>
          </>
        ) : current ? (
          <Report
            key={current.id}
            run={current}
            script={script}
            retry={
              current.id === latest?.id &&
              status.issue && (
                <Button variant="primary" disabled={blocked} onClick={showConfirmation}>
                  {action}
                </Button>
              )
            }
          />
        ) : (
          <p>{tr(!history ? 'loading' : history.failed ? 'historyFailed' : 'missingRun')}</p>
        )}
      </Modal>
    </div>
  );
};

const Page = (props: IPageProps) => {
  const { machine, id, onOpenDrawer } = props;
  const { state, connection, reload } = useRoutines(machine);
  const list = state.k === 'ready' ? state.v : null;
  const all = list?.routines ?? [];
  const current = all.find((r) => r.id === id);
  const [issues, setIssues] = useState(false);
  const [query, setQuery] = useState<string | null>(null);
  const search = useRef<HTMLInputElement>(null);
  const surface = useRef<HTMLDivElement>(null);
  const indexTop = useRef(0);
  useLayoutEffect(() => {
    if (!id && surface.current) surface.current.scrollTop = indexTop.current;
  }, [id]);
  const searching = query !== null;
  useLayoutEffect(() => {
    if (searching) search.current?.focus();
  }, [searching]);
  const attention = all.filter((r) => statusOf(r).issue);
  const rows = (issues ? attention : all).filter((r) =>
    r.name.toLowerCase().includes(query?.trim().toLowerCase() || ''),
  );
  const offline = connection === 'offline';
  const disabled = connection !== 'online';
  const warning = offline && (
    <div className="alert" data-tone="warn" role="status">
      <Icon name="wifi-off" />
      <div>
        <b>{tr('offline')}</b>
        <p>{tr('offlineHint')}</p>
      </div>
      <Button onClick={reload}>{tr('retry')}</Button>
    </div>
  );
  return (
    <div className="hx-automation page">
      <div
        className="surface"
        ref={surface}
        key={id || ''}
        onScroll={(e) => {
          if (!id) indexTop.current = e.currentTarget.scrollTop;
        }}
      >
        <RoundButton
          className="mobile"
          variant="ghost"
          icon="panel-left"
          label={tr('menu')}
          onClick={onOpenDrawer}
        />
        {state.k === 'loading' ? (
          <LaunchPending>
            <AppLaunch app="routines" />
          </LaunchPending>
        ) : state.k === 'failed' ? (
          <div className="blank">
            <LaunchFailed />
            <b>{tr('offTitle')}</b>
            <p>{state.error}</p>
            <Button onClick={reload}>{tr('retry')}</Button>
          </div>
        ) : id ? (
          current && list ? (
            <Detail
              {...props}
              r={current}
              list={list}
              disabled={disabled}
              reload={reload}
              warning={warning}
            />
          ) : (
            <div className="blank">
              <b>{tr('missing')}</b>
              <Button onClick={() => openRoutine()}>{tr('title')}</Button>
            </div>
          )
        ) : (
          <div className="wrap index-wrap">
            <div className="row between">
              <h1>{tr('title')}</h1>
              <Tooltip label={tr('createTip')}>
                <Button
                  className="new"
                  variant="primary"
                  icon="plus"
                  aria-label={tr('create')}
                  disabled={disabled}
                  onClick={() => startAutomationChat()}
                >
                  <span className="newlabel">{tr('create')}</span>
                </Button>
              </Tooltip>
            </div>
            {warning}
            {!all.length ? (
              <div className="blank">
                <b>{tr('emptyTitle')}</b>
                {tr('emptyText')}
              </div>
            ) : (
              <>
                <div className="row tools">
                  {searching ? (
                    <input
                      ref={search}
                      type="search"
                      className="find"
                      placeholder={tr('find')}
                      aria-label={tr('find')}
                      value={query}
                      onChange={(e) => setQuery(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === 'Escape') {
                          e.preventDefault();
                          setQuery(null);
                        }
                      }}
                    />
                  ) : (
                    <>
                      <button
                        type="button"
                        className="choice"
                        aria-pressed={!issues}
                        onClick={() => setIssues(false)}
                      >
                        {tr('all')} <span>{all.length}</span>
                      </button>
                      <button
                        type="button"
                        className="choice"
                        aria-pressed={issues}
                        onClick={() => setIssues(true)}
                      >
                        {tr('issues')}{' '}
                        <span className={attention.length ? 'attention' : 'quiet'}>{attention.length}</span>
                      </button>
                    </>
                  )}
                  <RoundButton
                    variant="ghost"
                    icon={searching ? 'x' : 'search'}
                    label={tr(searching ? 'closeSearch' : 'find')}
                    onClick={() => setQuery(searching ? null : '')}
                  />
                </div>
                <div className="list" data-filter={issues}>
                  {rows.map((r) => (
                    <Row key={r.id} r={r} offline={offline} />
                  ))}
                  {!rows.length && (
                    <div className="blank">
                      <b>{tr(issues && !query ? 'fine' : 'notFound')}</b>
                      {tr(issues && !query ? 'noIssues' : 'findHint')}
                    </div>
                  )}
                </div>
              </>
            )}
          </div>
        )}
      </div>
      {!id && !!rows.length && (
        <Legend active={rows.some((r) => r.last?.some((d) => marks[runKind(d)][0] === 'b'))} />
      )}
    </div>
  );
};

const RoutinesPage = (props: IPageProps) => <Page key={props.machine} {...props} />;
export default RoutinesPage;
