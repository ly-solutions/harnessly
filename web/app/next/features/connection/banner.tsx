// «Нет связи» as the design draws it (.hx-net): a pill at the top of the window, over everything and in the way of
// nothing. The conversation, the draft and the queue stay where they are; the pill says what happens — no connection
// and a try again in N s with «Переподключиться», then «Подключаемся», then «Снова на связи», which leaves by itself.
// A short loss (a machine's restart for an update, a blink of the network) passes unseen: messages wait in the outbox
// and a dictation is kept in the browser anyway, so the pill comes only once the loss has lasted LOSS_GRACE_MS.
import { useEffect, useMemo, useRef, useState } from 'react';
import { usePillWidth } from '@/next/ui/use-pill-width';
import { createPortal } from 'react-dom';
import { secondsToRetry } from '@/next/stores/connection';
import { setDataSaver, useDataSaver } from '@/next/core/net/data-saver';
import { checkNet, useOffline } from '@/next/offline/net';
import { openThisComputer, useThisComputer } from '@/next/offline/this-computer';
import { ROLLOUT, useRollout } from '@/next/features/rollout/rollout';
import type { Connection } from '@/next/protocol/v2';
import Icon, { type TIconName } from '@/next/ui/icon';
import { usePortalContainer } from '@/next/ui/portal';
import { usePresence } from '@/next/ui/presence';
import usePending, { isBusy } from '@/next/ui/use-pending';
import { useDelayed } from '@/next/ui/skeleton';
import { t } from '@/next/i18n';
import '@/next/styles/connection.css';

const EXIT_MS = 320;
/** How long «Снова на связи» stays before it leaves. */
const BACK_MS = 1600;
/** A state stays at least this long, so a quick lost → retry → lost does not flicker. */
const DWELL_MS = 700;
/** How long a loss goes unseen. A refusal that needs the person (sign in again, update the machine) shows at once. */
export const LOSS_GRACE_MS = 30_000;
const LOUD_CAUSES: ReadonlySet<string> = new Set(['unauthorized', 'proto']);

const NET = { lost: 'lost', retry: 'retry', back: 'back' } as const;
type TNet = (typeof NET)[keyof typeof NET];

const ICON: Record<TNet, TIconName> = { lost: 'wifi-off', retry: 'loader-circle', back: 'check' };

const WHY = {
  network: 'next.connection.network',
  'machine-unreachable': 'next.connection.machineAway',
  unauthorized: 'next.connection.unauthorized',
  proto: 'next.connection.proto',
  paused: 'next.connection.network',
} as const;

interface IPill {
  net: TNet;
  text: string;
  sub: string | null;
  canRetry: boolean;
}

/** Whole seconds tick while there is a countdown to show. */
const useSecond = (on: boolean): number => {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!on) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [on]);
  return now;
};

/** The pill as it should be, held until its last state has been up for DWELL_MS; the countdown updates at once. */
const useSteadyPill = (pill: IPill | null): IPill | null => {
  const [shown, setShown] = useState(pill);
  const since = useRef(0);
  useEffect(() => {
    if (pill === shown) return;
    const same = pill?.net === shown?.net;
    const wait = same ? 0 : Math.max(0, since.current + DWELL_MS - Date.now());
    const timer = setTimeout(() => {
      if (!same) since.current = Date.now();
      setShown(pill);
    }, wait);
    return () => clearTimeout(timer);
  }, [pill, shown]);
  return shown;
};

interface IBannerProps {
  connection: Connection | undefined;
  machineName: string;
  /** Tries now; resolves once the attempt is made. */
  onRetryNow: () => void;
  /** How long a loss goes unseen; the gallery shows it at once. */
  graceMs?: number;
}

const ConnectionBanner = ({ connection, machineName, onRetryNow, graceMs = LOSS_GRACE_MS }: IBannerProps) => {
  const container = usePortalContainer();
  const retry = usePending<'retry'>();
  const down = connection && (connection.k === 'stale' || connection.k === 'offline') ? connection : null;
  const loud = down?.k === 'offline' && LOUD_CAUSES.has(down.cause);
  // Counted from the last moment the link was live: the tries in between (connecting) do not start it over.
  const late = useDelayed(connection !== undefined && connection.k !== 'live', graceMs);
  // While the hub says an update is under way its own pill explains the losses; a refusal that needs the person still shows.
  const updating = useRollout() !== ROLLOUT.idle;
  const trouble = down && (loud || (late && !updating)) ? down : null;
  // The device itself is offline: that is said at once and alone, without a machine's countdown; what is on
  // screen is what the device kept, and the messages wait in the outbox.
  const offline = useOffline();
  const saving = useDataSaver();
  // Offline with a machine on this computer: the whole app is a click away, on the loopback.
  const here = useThisComputer() !== null;
  const away = offline || trouble !== null;
  // Once the connection was lost, the way back is shown too: «Подключаемся», then «Снова на связи» for a moment.
  const [lost, setLost] = useState(false);
  const [back, setBack] = useState(false);
  if (away && !lost) setLost(true);
  if (away && back) setBack(false);
  if (!away && lost && connection?.k === 'live') {
    setLost(false);
    setBack(true);
  }
  useEffect(() => {
    if (!back) return;
    const timer = setTimeout(() => setBack(false), BACK_MS);
    return () => clearTimeout(timer);
  }, [back]);

  const now = useSecond(!offline && trouble?.k === 'offline');
  const seconds = trouble && !offline ? secondsToRetry(trouble, now) : null;

  let net: TNet | null = null;
  if (away) net = NET.lost;
  else if (lost) net = NET.retry;
  else if (back) net = NET.back;

  let text = '';
  if (offline) text = t('next.offline.pill');
  else if (trouble?.k === 'stale') text = t('next.connection.stale', { machine: machineName });
  else if (trouble?.k === 'offline') text = t(WHY[trouble.cause], { machine: machineName });
  else if (net === NET.retry) text = t('next.connection.retrying');
  else if (net === NET.back) text = t('next.connection.back');

  const canRetry =
    offline ||
    trouble?.k === 'stale' ||
    trouble?.cause === 'network' ||
    trouble?.cause === 'machine-unreachable';
  const sub = seconds !== null ? t('next.connection.retryIn', { s: seconds }) : null;

  const pill = useMemo<IPill | null>(
    () => (net ? { net, text, sub, canRetry: !!canRetry } : null),
    [net, text, sub, canRetry],
  );
  const { value, state } = usePresence(useSteadyPill(pill), EXIT_MS);
  const { outer, inner } = usePillWidth();
  const host = container?.current;
  if (!value || !host) return null;

  return createPortal(
    <div
      ref={outer}
      className="hx-net"
      role="status"
      aria-live="polite"
      data-state={state === 'closing' ? 'closing' : value.net}
    >
      {/* Keyed by the state: a new state fades in over the old one while the pill eases to its new width. */}
      <span ref={inner} key={value.net} className="hx-net__in">
        <Icon name={ICON[value.net]} size="sm" className="hx-net__icon" />
        <span className="hx-net__text">{value.text}</span>
        {value.sub && <span className="hx-net__sub">{value.sub}</span>}
        {value.net === NET.lost && value.canRetry && (
          <button
            type="button"
            className="hx-net__now hx-net__saver"
            aria-label={t('next.settings.general.dataSaver')}
            aria-pressed={saving}
            title={t('next.settings.general.dataSaver.hint')}
            onClick={() => setDataSaver(!saving)}
          >
            {t('next.settings.general.dataSaver')}
            {saving && <Icon name="check" size="sm" />}
          </button>
        )}
        {offline && here && (
          <button type="button" className="hx-net__now" onClick={() => openThisComputer()}>
            <span className="hx-net__now-long">{t('next.thisComputer.open')}</span>
            <span className="hx-net__now-short" aria-hidden="true">
              {t('next.thisComputer.openShort')}
            </span>
          </button>
        )}
        {value.canRetry && (
          <button
            type="button"
            className="hx-net__now"
            disabled={isBusy(retry.phase)}
            aria-label={offline ? t('next.offline.check') : t('next.connection.now')}
            onClick={() =>
              retry.run('retry', async () => {
                if (offline) await checkNet();
                else onRetryNow();
              })
            }
          >
            {/* On a very narrow screen the button says it shorter, so it never leaves the pill. */}
            <span className="hx-net__now-long">
              {offline ? t('next.offline.check') : t('next.connection.now')}
            </span>
            <span className="hx-net__now-short" aria-hidden="true">
              {offline ? t('next.offline.check') : t('next.connection.nowShort')}
            </span>
          </button>
        )}
      </span>
    </div>,
    host,
  );
};

export default ConnectionBanner;
