import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react';
import { setDataSaver, useDataSaver } from '@/next/core/net/data-saver';
import { appConfig } from '@/platform/config';
import { messageFor, type WorkspaceState } from '@/next/workspace-ui/contract';
import { WorkspaceCopy } from '@/next/workspace-ui/copy';
import { t, locale } from '@/next/i18n';
import { useDeadline } from '@/next/ui/use-deadline';
import Icon from '@/next/ui/icon';
import { endpoint, fetchAccess, type Access, type Problem } from '@/next/workspace-ui/access';
import './notice.css';

const OfflineChoice = lazy(() => import('./offline-choice'));

const icons: Record<WorkspaceState, string> = {
  'machines.empty': 'server',
  'machines.needsTrust': 'shield-question',
  'machines.blocked': 'shield-off',
  'machines.offline': 'wifi-off',
  'workspace.unavailable': 'wifi-off',
};
const DEFAULT_SLOT = {
  empty: 'machines.empty',
  offline: 'machines.offline',
  unavailable: 'workspace.unavailable',
} as const;
const STEP = 30_000;
interface Props {
  problem: Problem;
  onRetry: () => Promise<void>;
  hubEntry: string | null;
}

export default function WorkspaceNotice({ problem, onRetry, hubEntry }: Props) {
  const saving = useDataSaver();
  const { workspaceExtension } = appConfig();
  const url = endpoint(appConfig(), location.origin);
  const [result, setResult] = useState<Access | null>(null);
  const [selected, select] = useState('');
  const [busy, setBusy] = useState(false);
  const [feedback, say] = useState('');
  const [cooldown, setCooldown] = useState<{ id: string; until: number } | null>(null);
  const [tick, setTick] = useState(0);
  const request = useRef<AbortController | null>(null);
  const first = useRef(false);
  const pending = result?.machines.find((m) => m.id === selected) ?? result?.machines[0];
  const machine = problem === 'empty' || problem === 'offline' ? pending : null;
  const machineId = machine?.id;
  const [review, setReview] = useState(problem === 'empty');
  const showRequest = !!machine && review;
  const slot: WorkspaceState = showRequest
    ? machine.state === 'needs_trust'
      ? 'machines.needsTrust'
      : 'machines.blocked'
    : DEFAULT_SLOT[problem];
  const msg = messageFor(workspaceExtension ?? result?.workspaceExtension, slot, locale());
  const [now, setNow] = useState(() => Date.now());
  const until = Math.max(
    machineId && cooldown?.id === machineId ? cooldown.until : 0,
    Date.parse(machine?.retryAt || '') || 0,
  );
  const waiting = until > now;
  useEffect(() => {
    if (!waiting) return;
    const timer = setTimeout(() => setNow(Date.now()), Math.max(0, Math.min(until - Date.now(), 2147483647)));
    return () => clearTimeout(timer);
  }, [until, waiting, now]);
  const run = useCallback(
    async (how: 'read' | 'send' | 'retry', id?: string) => {
      if (request.current && how === 'read') return;
      request.current?.abort();
      const abort = new AbortController();
      request.current = abort;
      const own = () => request.current === abort;
      const end = setTimeout(() => abort.abort(), 10000);
      try {
        if (how !== 'read') {
          setBusy(true);
          say('');
        }
        if (how === 'retry') {
          await onRetry();
          if (!own()) return;
          say(t('next.workspace.checked'));
          if (problem === 'unavailable') return;
        }
        if (!url) return;
        const response = await fetchAccess(url, abort.signal, id);
        if (!own()) return;
        if (response.data) {
          setNow(Date.now());
          setResult(response.data);
          if (how === 'send') say(t('next.workspace.sent'));
          if (how === 'read' && response.data.state === 'ready' && problem === 'empty' && !first.current) {
            first.current = true;
            await onRetry();
          }
        } else if (how === 'send' && id) {
          if (response.status === 429) {
            setCooldown({ id, until: Date.now() + 1000 * (response.retry || 60) });
            say(t('next.workspace.slow'));
          } else {
            say(t(response.status === 409 ? 'next.workspace.changed' : 'next.workspace.sendError'));
          }
          setTick((v) => v + 1);
        }
      } catch {
        if (own() && how !== 'read') say(t('next.workspace.sendError'));
      } finally {
        clearTimeout(end);
        if (own()) {
          request.current = null;
          setBusy(false);
        }
      }
    },
    [onRetry, problem, url],
  );
  useEffect(() => {
    if (!url || problem === 'unavailable') return;
    const refresh = () => {
      if (document.visibilityState !== 'hidden') void run('read');
    };
    refresh();
    const timer = window.setInterval(refresh, STEP);
    window.addEventListener('focus', refresh);
    return () => {
      clearInterval(timer);
      window.removeEventListener('focus', refresh);
      request.current?.abort();
      request.current = null;
    };
  }, [run, url, problem, tick]);
  const delay = useDeadline(problem === 'empty' && !!url && !result, 1500);
  if (problem === 'empty' && url && !result && !delay.expired)
    return <div className="hx-stage hx-access" aria-busy="true" />;
  const submitted = !!machine?.requestedAt;
  const text =
    feedback ||
    (submitted
      ? t(machine?.state === 'blocked' ? 'next.workspace.connectionSent' : 'next.workspace.trustSent')
      : '');
  const hubLink = url ? url.slice(0, -'/api/me/workspace-access'.length) + '/hub/machines' : hubEntry;
  const action = showRequest
    ? submitted
      ? 'remind'
      : machine.state === 'blocked'
        ? 'connect'
        : 'request'
    : problem === 'offline'
      ? 'check'
      : 'retry';
  return (
    <div className="hx-stage hx-access" data-slot={slot}>
      <section className="hx-access__content" aria-labelledby="workspace-state">
        <div className="hx-access__icon" aria-hidden="true">
          <Icon name={icons[slot]} />
          <span>
            <Icon name={showRequest ? 'clock' : problem === 'empty' ? 'plus' : 'x'} size="sm" />
          </span>
        </div>
        <h1 id="workspace-state">{msg.title ?? t('next.workspace.' + slot + '.title')}</h1>
        <div className="hx-access__desc">
          <WorkspaceCopy description={msg.description ?? t('next.workspace.' + slot + '.description')} />
        </div>
        {showRequest && (
          <div className="hx-access__devices">
            {result?.machines.map((m) => (
              <button
                type="button"
                className="hx-access__device"
                key={m.id}
                aria-pressed={m.id === machineId}
                disabled={busy || result.machines.length === 1}
                onClick={() => {
                  select(m.id);
                  say('');
                }}
              >
                <Icon name="server" />
                <span>
                  <b>{m.name || m.id}</b>
                  <small>
                    {t(m.state === 'blocked' ? 'next.workspace.restricted' : 'next.workspace.pending')}
                  </small>
                </span>
                {result.machines.length > 1 && m.id === machineId && <Icon name="check" />}
              </button>
            ))}
          </div>
        )}
        <div className="hx-access__actions">
          {!showRequest && problem === 'empty' && hubLink ? (
            <a className="hx-btn" data-variant="primary" href={hubLink}>
              <Icon name="server" size="sm" />
              {t('next.workspace.machines')}
            </a>
          ) : (
            <button
              className="hx-btn"
              data-variant="primary"
              type="button"
              aria-busy={busy}
              disabled={busy || (!!showRequest && waiting)}
              onClick={() => void run(showRequest ? 'send' : 'retry', showRequest ? machineId : undefined)}
            >
              <Icon name={busy ? 'loader-circle' : showRequest ? 'bell' : 'rotate-cw'} size="sm" />
              {t('next.workspace.' + action)}
            </button>
          )}
          {!showRequest && problem !== 'empty' && (
            <button
              className="hx-btn"
              data-variant="ghost"
              type="button"
              aria-pressed={saving}
              title={t('next.settings.general.dataSaver.hint')}
              onClick={() => setDataSaver(!saving)}
            >
              {saving && <Icon name="check" size="sm" />}
              {t('next.settings.general.dataSaver')}
            </button>
          )}
          {showRequest && (
            <button
              type="button"
              className="hx-btn"
              data-variant="ghost"
              disabled={busy}
              onClick={() => {
                void run('retry');
              }}
            >
              {t('next.workspace.recheck')}
            </button>
          )}
          {problem === 'empty' && !showRequest && hubLink && (
            <button
              className="hx-btn"
              data-variant="ghost"
              type="button"
              disabled={busy}
              onClick={() => {
                void run('retry');
              }}
            >
              {t('next.workspace.recheck')}
            </button>
          )}
        </div>
        <div className="hx-access__status" role="status">
          {text}
          {showRequest &&
            waiting &&
            submitted &&
            machine.retryAt &&
            Number.isFinite(Date.parse(machine.retryAt)) && (
              <span>
                {t('next.workspace.nextReminder', {
                  time: new Date(machine.retryAt).toLocaleTimeString(locale(), {
                    hour: '2-digit',
                    minute: '2-digit',
                  }),
                })}
              </span>
            )}
        </div>
        {problem === 'offline' && machine && (
          <button
            className="hx-btn"
            data-variant="ghost"
            type="button"
            onClick={() => {
              setReview(!review);
              say('');
            }}
          >
            {t(review ? 'next.workspace.backToOffline' : 'next.workspace.otherPending')}
          </button>
        )}
        {msg.actions?.length ? (
          <div className="hx-access__links">
            {msg.actions.map((a, i) => (
              <a key={i} href={a.href} target="_blank" rel="noopener noreferrer">
                {a.label}
                <Icon name="arrow-up-right" size="sm" />
              </a>
            ))}
          </div>
        ) : null}
        {problem === 'unavailable' && (
          <Suspense fallback={null}>
            <OfflineChoice />
          </Suspense>
        )}
      </section>
    </div>
  );
}
