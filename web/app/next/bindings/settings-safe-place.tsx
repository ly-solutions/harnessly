// Where the machine the page has open keeps its safe, in Settings → Machines: a machine that keeps it in its own file
// although its hub has a safe says what does not reach the person's other machines, and moves by a press. After the move
// it lists the secrets that stayed, with a choice for each name that has two values.
import { useEffect, useState } from 'react';
import { FormError, Group, Row, SetButton } from '@/next/features/settings/rows';
import {
  chooseSecret,
  loadSafePlace,
  moveSafe,
  placeOutcome,
  returnSafe,
  type ISafePlace,
} from '@/next/features/settings/safe-place-api';
import { t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';

/** A machine that needs nothing said: no safe in its hub, or the hub's from the start with nothing left behind. */
const isQuiet = (safe: ISafePlace): boolean =>
  safe.state === 'none' || (safe.place === 'hub' && !safe.chosen && safe.left.length === 0);

const SafePlace = ({ machine, onMoved }: { machine: MachineId; onMoved?: () => void }) => {
  const [read, setRead] = useState<{ machine: MachineId; safe: ISafePlace } | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [failed, setFailed] = useState<{ error: string; away: boolean } | null>(null);
  useEffect(() => {
    let live = true;
    void loadSafePlace(machine).then((safe) => {
      if (!live) return;
      setRead(safe ? { machine, safe } : null);
      setFailed(null);
    });
    return () => {
      live = false;
    };
  }, [machine]);
  if (read?.machine !== machine || isQuiet(read.safe)) return null;
  const { safe } = read;

  const run = async (what: string, call: () => ReturnType<typeof moveSafe>) => {
    setBusy(what);
    setFailed(null);
    const got = placeOutcome(await call());
    setBusy(null);
    if ('error' in got) {
      setFailed(got);
      return;
    }
    setRead((now) => (now?.machine === machine && got.place ? { machine, safe: got.place } : now));
    onMoved?.();
  };
  const choice = (id: string, use: 'here' | 'hub') => (
    <SetButton
      key={use}
      tone="ghost"
      busy={busy === `${use}:${id}`}
      disabled={busy !== null}
      onClick={() => void run(`${use}:${id}`, () => chooseSecret(machine, id, use))}
    >
      {t(use === 'here' ? 'next.safePlace.useHere' : 'next.safePlace.useHub')}
    </SetButton>
  );

  const foot = [
    // One of the two choices reaches the person's other machines: said before it is pressed.
    safe.left.some((left) => left.choices.includes('here')) ? t('next.safePlace.chooseHint') : null,
    safe.canMove ? t('next.safePlace.willMove') : null,
    safe.canMove && safe.handed ? t('next.safePlace.handed') : null,
    safe.canReturn ? t('next.safePlace.willReturn') : null,
    safe.stays > 0 ? t('next.safePlace.stays') : null,
  ].filter(Boolean);

  return (
    <Group title={t('next.safePlace.title')} foot={foot.length > 0 ? foot.join(' ') : undefined}>
      <Row
        type="seg"
        label={t(safe.place === 'hub' ? 'next.safePlace.hub' : 'next.safePlace.local')}
        hint={safe.message}
      >
        {safe.canMove && (
          <SetButton
            tone="primary"
            busy={busy === 'move'}
            disabled={busy !== null}
            onClick={() => void run('move', () => moveSafe(machine))}
          >
            {t(safe.state === 'unfinished' ? 'next.safePlace.goOn' : 'next.safePlace.move')}
          </SetButton>
        )}
        {safe.canReturn && (
          <SetButton
            tone="ghost"
            busy={busy === 'return'}
            disabled={busy !== null}
            onClick={() => void run('return', () => returnSafe(machine, false))}
          >
            {t('next.safePlace.return')}
          </SetButton>
        )}
      </Row>
      {safe.left.map((left) => (
        <Row key={left.id} type="seg" label={left.name} hint={left.message}>
          {left.choices.map((use) => choice(left.id, use))}
        </Row>
      ))}
      {failed && <FormError>{failed.error}</FormError>}
      {failed?.away && safe.canReturn && (
        <Row type="link" label={t('next.safePlace.anyway')} hint={t('next.safePlace.anywayHint')}>
          <SetButton
            tone="ghost"
            busy={busy === 'anyway'}
            disabled={busy !== null}
            onClick={() => void run('anyway', () => returnSafe(machine, true))}
          >
            {t('next.safePlace.return')}
          </SetButton>
        </Row>
      )}
    </Group>
  );
};

export default SafePlace;
