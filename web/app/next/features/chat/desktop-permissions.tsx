import { useEffect, useState } from 'react';
import { calmPoll } from '@/next/core/net/calm-poll';
import { t } from '@/next/i18n';
import type { ConvId, MachineId } from '@/next/protocol/v2';
import { toast } from '@/next/ui/toast';
import { appConfig } from '@/platform/config';

export const DESKTOP_DEVICES_CHANGED = 'harnessly:desktop-devices-changed';

type DesktopPermissionRequest = {
  requestId: string;
  deviceId: string;
  kind: 'files' | 'computerUse' | 'browser';
  target: string;
  reason: string;
  agent: { machineId: string; conversationId: string };
  expiresAt: number;
};
type DesktopPermissionDecision = 'allow' | 'deny';
type Device = { id: string; name: string; os: string; online: boolean };
type RequestCard = { request: DesktopPermissionRequest; deviceName: string };
const requestKey = (request: DesktopPermissionRequest) => `${request.deviceId}/${request.requestId}`;
const permissionsPath = (device: string) =>
  `/api/me/devices/${encodeURIComponent(device)}/permission-requests`;

const requestHub = (hubUrl: string, path: string, options?: RequestInit) =>
  fetch(hubUrl.replace(/\/$/, '') + path, {
    credentials: 'include',
    signal: AbortSignal.timeout(12_000),
    ...options,
  });

const getHub = async <T,>(
  hubUrl: string,
  path: string,
  lifetime: AbortSignal,
  unavailable?: T,
): Promise<T> => {
  const response = await requestHub(hubUrl, path, {
    signal: AbortSignal.any([lifetime, AbortSignal.timeout(12_000)]),
  });
  if (response.status === 404 && unavailable !== undefined) return unavailable;
  if (!response.ok) throw new Error(`Hub returned HTTP ${response.status}`);
  return (await response.json()) as T;
};

const Request = ({
  card,
  hubUrl,
  machineName,
  onDecided,
}: {
  card: RequestCard;
  hubUrl: string;
  machineName: string;
  onDecided: (key: string) => void;
}) => {
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const { request, deviceName } = card;
  const decide = async (decision: DesktopPermissionDecision) => {
    setSaving(true);
    setError('');
    try {
      const path = `${permissionsPath(request.deviceId)}/${encodeURIComponent(request.requestId)}`;
      const response = await requestHub(hubUrl, path, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ decision }),
      });
      if (response.status === 404) {
        onDecided(requestKey(request));
        toast(t('next.desktopAccess.expired'));
        return;
      }
      if (!response.ok) throw new Error(`Hub returned HTTP ${response.status}`);
      const result = await response.json();
      const expected = decision === 'allow' ? 'allowed' : 'denied';
      if (result.state !== expected) throw new Error('Permission decision was not confirmed');
      onDecided(requestKey(request));
      toast(t(`next.desktopAccess.${expected}`));
    } catch {
      setError(t('next.desktopAccess.failed'));
    } finally {
      setSaving(false);
    }
  };
  return (
    <article
      className="hx-gate"
      aria-label={t('next.desktopAccess.title')}
      data-desktop-permission={request.kind}
    >
      <div className="hx-gate__head">
        <strong className="hx-gate__title">{t(`next.desktopAccess.${request.kind}`)}</strong>
        <span className="hx-gate__where" title={deviceName}>
          {deviceName}
        </span>
      </div>
      {request.target && <p className="hx-desktop-permission__target">{request.target}</p>}
      <p className="hx-desktop-permission__reason">{request.reason}</p>
      <p className="hx-desktop-permission__reason">
        {t('next.desktopAccess.agent', { machine: machineName })}
      </p>
      {error && <p role="alert">{error}</p>}
      <div className="hx-gate__acts">
        <button type="button" className="hx-gate__btn" disabled={saving} onClick={() => void decide('deny')}>
          {t('next.desktopAccess.deny')}
        </button>
        <button
          type="button"
          className="hx-gate__btn"
          data-variant="primary"
          disabled={saving}
          onClick={() => void decide('allow')}
        >
          {t('next.desktopAccess.allow')}
        </button>
      </div>
    </article>
  );
};

/** Pending device requests belong to one chat, even when several workspaces share a hub. */
const ChatDesktopPermissions = ({
  machine,
  machineName,
  conversation,
}: {
  machine: MachineId;
  machineName: string;
  conversation: ConvId;
}) => {
  const hubUrl = appConfig().hubUrl;
  const [cards, setCards] = useState<RequestCard[]>([]);
  const [decided, setDecided] = useState<string[]>([]);
  const [devicesRevision, setDevicesRevision] = useState(0);
  useEffect(() => {
    const refresh = () => setDevicesRevision((revision) => revision + 1);
    window.addEventListener(DESKTOP_DEVICES_CHANGED, refresh);
    return () => window.removeEventListener(DESKTOP_DEVICES_CHANGED, refresh);
  }, []);
  useEffect(() => {
    if (!hubUrl) return;
    const lifetime = new AbortController();
    let devices: Device[] = [];
    let checked = 0;
    let signature = '';
    const stop = calmPoll({
      base: 8000,
      max: 60_000,
      look: async () => {
        if (Date.now() - checked > 30_000) {
          const result = await getHub<{ devices: Device[] }>(hubUrl, '/api/me/devices', lifetime.signal, {
            devices: [],
          });
          devices = result.devices.filter((device) => device.online && device.os === 'macos');
          // After opt-in the Mac may still be reconnecting. Keep checking the list until there is an online Mac.
          if (devices.length !== 0) checked = Date.now();
        }
        const snapshots = await Promise.allSettled(
          devices.map(async (device) => {
            const { requests } = await getHub<{ requests: DesktopPermissionRequest[] }>(
              hubUrl,
              permissionsPath(device.id),
              lifetime.signal,
            );
            return requests
              .filter(
                (request) =>
                  request.deviceId === device.id &&
                  request.agent.machineId === machine &&
                  request.agent.conversationId === conversation &&
                  request.expiresAt > Date.now(),
              )
              .map((request) => ({ request, deviceName: device.name }));
          }),
        );
        if (lifetime.signal.aborted) return false;
        const cards = snapshots.flatMap((snapshot) =>
          snapshot.status === 'fulfilled' ? snapshot.value : [],
        );
        const next = JSON.stringify(cards);
        if (signature !== next) {
          signature = next;
          setCards(cards);
        }
        return cards.length > 0;
      },
    });
    return () => {
      stop();
      lifetime.abort();
    };
  }, [hubUrl, machine, conversation, devicesRevision]);

  if (!hubUrl) return null;
  return cards
    .filter(({ request }) => !decided.includes(requestKey(request)))
    .map((card) => (
      <Request
        key={requestKey(card.request)}
        card={card}
        hubUrl={hubUrl}
        machineName={machineName}
        onDecided={(key) => setDecided((keys) => [...keys, key])}
      />
    ));
};

export default ChatDesktopPermissions;
