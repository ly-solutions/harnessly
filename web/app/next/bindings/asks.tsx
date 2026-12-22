// «People» of the machine on screen: its asks from the shared list, a row opens the ask in a dialog that answers it
// and leads to the asking agent's chat.
import { useCallback, useEffect, useMemo, useState } from 'react';
import { askActions } from '@/next/features/asks/ask-step';
import { AskDialog, PeopleSection, peopleAsks } from '@/next/features/asks/people-section';
import { useAsks } from '@/next/features/asks/store';
import type { IAsk } from '@/next/features/asks/api';
import type { MachineId } from '@/next/protocol/v2';
import { goTo, ROUTE } from '@/next/routes/routes';

/** The clock of «N min left» and of which closed asks are still recent. */
const useMinute = () => {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 60_000);
    return () => clearInterval(timer);
  }, []);
  return now;
};

/** «People» as data, for a sidebar drawn elsewhere (Harnessly Desktop's shared sidebar): its rows open the dialog here. */
export interface IPeopleShare {
  asks: readonly IAsk[];
  now: number;
  onOpen: (id: string) => void;
}

export const PeopleBlock = ({
  machine,
  onShare,
}: {
  machine: MachineId | null;
  /** The rows are drawn elsewhere: they go there as data, this draws the dialog alone. */
  onShare?: (people: IPeopleShare) => void;
}) => {
  const asks = useAsks(machine);
  const now = useMinute();
  const [open, setOpen] = useState(false);
  // The ask stays in the dialog while it closes.
  const [shown, setShown] = useState<string | null>(null);
  const ask = (asks ?? []).find((a) => a.id === shown) ?? null;
  const close = () => setOpen(false);
  const actions =
    machine && ask
      ? askActions(
          machine,
          ask.id,
          ask.conversation
            ? () => {
                close();
                goTo({ kind: ROUTE.chat, id: ask.conversation });
              }
            : undefined,
        )
      : null;
  const rows = useMemo(() => peopleAsks(asks, now), [asks, now]);
  const openAsk = useCallback((id: string) => {
    setShown(id);
    setOpen(true);
  }, []);
  useEffect(() => {
    onShare?.({ asks: rows, now, onOpen: openAsk });
  }, [onShare, rows, now, openAsk]);
  return (
    <>
      {!onShare && <PeopleSection asks={rows} now={now} onOpen={openAsk} />}
      <AskDialog ask={ask} open={open} actions={actions} onClose={close} />
    </>
  );
};
