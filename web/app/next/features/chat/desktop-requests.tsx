import { useEffect, useState } from 'react';
import { calmPoll } from '@/next/core/net/calm-poll';
import { t } from '@/next/i18n';
import type { ConvId, MachineId } from '@/next/protocol/v2';
import { MAC_APP_URL } from '@/next/features/update/shell-notice';
import { appConfig } from '@/platform/config';
import { DESKTOP_DEVICES_CHANGED } from './desktop-permissions';

type DesktopRequest = {
  requestId: string;
  kind: 'enableDevices' | 'openMacApp';
  agent: { machineId: string; conversationId: string };
  expiresAt: number;
};

const route = '/api/me/desktop-requests';

function DesktopRequestCard({
  origin,
  request,
  finished,
}: {
  origin: string;
  request: DesktopRequest;
  finished: () => void;
}) {
  const [saving, setSaving] = useState(false);
  const [failed, setFailed] = useState(false);
  const enable = request.kind === 'enableDevices';
  const title = t(enable ? 'next.desktopRequest.enableTitle' : 'next.desktopRequest.openTitle');

  async function decide(decision: 'allow' | 'deny') {
    setSaving(true);
    setFailed(false);
    try {
      const response = await fetch(`${origin}${route}/${encodeURIComponent(request.requestId)}`, {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ decision }),
        signal: AbortSignal.timeout(12_000),
        keepalive: !enable && decision === 'allow',
      });
      if (!response.ok && response.status !== 404 && response.status !== 409) {
        throw new Error('Desktop decision failed');
      }
      if (enable && decision === 'allow' && response.ok) {
        window.dispatchEvent(new Event(DESKTOP_DEVICES_CHANGED));
      }
      finished();
    } catch {
      setFailed(true);
    } finally {
      setSaving(false);
    }
  }

  return (
    <article className="hx-gate" aria-label={title} data-desktop-request={request.kind}>
      <div className="hx-gate__head">
        <strong className="hx-gate__title">{title}</strong>
      </div>
      {!enable && (
        <p className="hx-desktop-permission__reason">
          {t('next.desktopRequest.openText')}{' '}
          <a href={MAC_APP_URL} target="_blank" rel="noopener noreferrer">
            {t('next.desktopRequest.download')}
          </a>
        </p>
      )}
      {failed && <p role="alert">{t('next.desktopRequest.failed')}</p>}
      <div className="hx-gate__acts">
        <button type="button" className="hx-gate__btn" disabled={saving} onClick={() => void decide('deny')}>
          {t('next.desktopRequest.notNow')}
        </button>
        {enable ? (
          <button
            type="button"
            className="hx-gate__btn"
            data-variant="primary"
            disabled={saving}
            onClick={() => void decide('allow')}
          >
            {t('next.desktopRequest.enable')}
          </button>
        ) : (
          <a
            className="hx-gate__btn"
            data-variant="primary"
            href={`harnessly://add-workspace?url=${encodeURIComponent(origin)}`}
            aria-disabled={saving}
            onClick={(event) => {
              if (saving) event.preventDefault();
              else void decide('allow');
            }}
          >
            {t('next.desktopRequest.open')}
          </a>
        )}
      </div>
    </article>
  );
}

export default function ChatDesktopRequests({
  machine,
  conversation,
}: {
  machine: MachineId;
  conversation: ConvId;
}) {
  const origin = appConfig().hubUrl;
  const [requests, setRequests] = useState<DesktopRequest[]>([]);
  const [decided, setDecided] = useState<string[]>([]);

  useEffect(() => {
    if (!origin) return;
    const lifetime = new AbortController();
    const query = new URLSearchParams({ machineId: machine, conversationId: conversation });
    let last = '';
    const stop = calmPoll({
      base: 8000,
      max: 16000,
      look: async () => {
        const response = await fetch(`${origin}${route}?${query}`, {
          credentials: 'include',
          signal: AbortSignal.any([lifetime.signal, AbortSignal.timeout(12_000)]),
        });
        if (!response.ok) return false;
        const body = (await response.json()) as { requests: DesktopRequest[] };
        const matching = body.requests.filter(
          (request) =>
            request.agent.machineId === machine &&
            request.agent.conversationId === conversation &&
            (request.kind === 'enableDevices' || request.kind === 'openMacApp') &&
            request.expiresAt > Date.now(),
        );
        const snapshot = JSON.stringify(matching);
        if (!lifetime.signal.aborted && snapshot !== last) {
          last = snapshot;
          setRequests(matching);
        }
        return matching.length > 0;
      },
    });
    return () => {
      stop();
      lifetime.abort();
    };
  }, [origin, machine, conversation]);

  if (!origin) return null;
  return requests
    .filter((request) => !decided.includes(request.requestId))
    .map((request) => (
      <DesktopRequestCard
        key={request.requestId}
        origin={origin}
        request={request}
        finished={() => setDecided((ids) => [...ids, request.requestId])}
      />
    ));
}
