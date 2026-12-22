// The line of what follows the person to all their machines, or not: the accounts above the providers «По API», the
// connections above their list, the memory in «Machines». It says what
// the machine said (on, off, refused by the hub or by the machine, an older hub), when it was in step last, and folds
// out the ones that did not travel with the reason for each. A machine without a hub's safe has no such line.
import { useState } from 'react';
import type { IExtSync, IExtSyncLeft } from '@/next/features/settings/ext-providers-api';
import { FormError, Row, SetButton } from '@/next/features/settings/rows';
import { t } from '@/next/i18n';
import { formatAgoFull } from '@/next/i18n/format';
import Icon from '@/next/ui/icon';
import Switch from '@/next/ui/switch';

const BUSY = { turn: 'turn', now: 'now' } as const;

interface IExtSyncLineProps {
  /** What follows; the accounts when nothing else is said. */
  title?: string;
  sync: IExtSync;
  /** Turns the sync on or off; the words of why not, or null. */
  onSync: (on: boolean) => Promise<string | null>;
  /** One round now; the words of why it did not start, or null. */
  onSyncNow: () => Promise<string | null>;
}

const Left = ({ left }: { left: IExtSyncLeft }) => (
  <li className="hx-extp-sync__left">
    <b>{left.name}</b>
    <span>{left.message || left.reason}</span>
  </li>
);

const ExtSyncLine = ({
  title = t('next.extProviders.sync.title'),
  sync,
  onSync,
  onSyncNow,
}: IExtSyncLineProps) => {
  const [busy, setBusy] = useState<(typeof BUSY)[keyof typeof BUSY] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [open, setOpen] = useState(false);
  const run = async (what: (typeof BUSY)[keyof typeof BUSY], act: () => Promise<string | null>) => {
    if (busy) return;
    setBusy(what);
    setError(null);
    setError(await act());
    setBusy(null);
  };
  const left = sync.here.length + sync.waiting.length;
  const at = sync.on && sync.at > 0 ? formatAgoFull(sync.at, sync.readAt) : null;
  return (
    <div className="hx-set__card hx-extp-sync" data-state={sync.state}>
      <Row
        type="switch"
        label={title}
        hint={at === null ? sync.message : `${sync.message} ${t('next.extProviders.sync.at', { when: at })}`}
        busy={busy === BUSY.turn}
      >
        <Switch
          label={title}
          checked={sync.on}
          disabled={sync.pinned || busy !== null}
          onChange={(on) => void run(BUSY.turn, () => onSync(on))}
        />
      </Row>
      {error && <FormError className="hx-extp-sync__err">{error}</FormError>}
      {(sync.on || left > 0) && (
        <div className="hx-extp-sync__acts">
          {left > 0 && (
            <button
              type="button"
              className="hx-extp__toggle"
              aria-expanded={open}
              onClick={() => setOpen((was) => !was)}
            >
              {t('next.extProviders.sync.left', { n: left })}
              <Icon name="chevron-down" size="sm" />
            </button>
          )}
          <span className="hx-extp__gap" />
          {sync.on && (
            <SetButton
              tone="ghost"
              icon="refresh-cw"
              busy={busy === BUSY.now}
              disabled={busy !== null}
              onClick={() => void run(BUSY.now, onSyncNow)}
            >
              {t('next.extProviders.sync.now')}
            </SetButton>
          )}
        </div>
      )}
      {open && left > 0 && (
        <ul className="hx-extp-sync__list">
          {sync.here.map((l) => (
            <Left key={`here-${l.id}`} left={l} />
          ))}
          {sync.waiting.map((l) => (
            <Left key={`waiting-${l.id}`} left={l} />
          ))}
        </ul>
      )}
    </div>
  );
};

export default ExtSyncLine;
