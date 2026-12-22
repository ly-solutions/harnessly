// A file that did not open, said one way in every view of the pane: why, in words, «Повторить» when asking again may help,
// and «Скачать» when the file is there and only the pane cannot show it. It also opens by itself: when the machine answers
// again, and when the file is written anew (an agent still writing it was the usual reason it would not open).
import { useEffect, useEffectEvent, useRef } from 'react';
import type { ConvId, MachineId } from '@/next/protocol/v2';
import { t } from '@/next/i18n';
import LoadFailed from '@/next/ui/load-failed';
import { saveFrom } from '@/next/features/pane/download';
import { curable, FAULT, type TFileFault } from '@/next/features/pane/file-fault';
import { fileRevision } from '@/next/features/pane/sheet/file-bytes';
import { useFileLook } from '@/next/features/pane/use-file-changes';

interface IFileFailedProps {
  machine: MachineId;
  conv: ConvId;
  path: string;
  fault: TFileFault;
  /** What the view says of a file it cannot read («Документ не открылся. Скачайте его…»). */
  title: string;
  saveHref: string;
  onRetry: () => void;
}

const FileFailed = ({ machine, conv, path, fault, title, saveHref, onRetry }: IFileFailedProps) => {
  // undefined: not asked yet; null: the machine did not answer with the file.
  const seen = useRef<string | null | undefined>(undefined);
  const alive = useRef(true);
  const look = () => {
    void fileRevision(machine, path, undefined, conv).then(
      (revision) => {
        const before = seen.current;
        seen.current = revision;
        // Only what changed is a reason to ask again: a file that stays as it was would fail the same way for ever.
        if (alive.current && before !== undefined && before !== revision) onRetry();
      },
      () => {
        seen.current = null;
      },
    );
  };
  const lookNow = useEffectEvent(look);
  useEffect(() => {
    alive.current = true;
    lookNow();
    return () => {
      alive.current = false;
    };
  }, []);
  useFileLook(look, curable(fault));

  const inFile = fault === FAULT.unreadable;
  const savable = inFile || fault === FAULT.tooBig;
  const save = savable
    ? { label: t('next.delivered.save'), icon: 'download', onClick: () => saveFrom(saveHref) }
    : null;
  return (
    <LoadFailed
      title={inFile ? title : t('next.load.file')}
      reason={inFile ? null : t(`next.fileFault.${fault}`)}
      onRetry={curable(fault) ? onRetry : null}
      action={save}
      secondaryAction={save}
    />
  );
};

export default FileFailed;
