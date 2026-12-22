// «What follows you to this machine» in Settings → Machines: a row for the API accounts, the connections and the memory
// of the projects — on or off with the machine's own words, when each was in step last and how many did not come. The
// accounts and the connections open their pages, the memory folds out here: it has no page of its own.
import { useState } from 'react';
import type { IExtSync } from '@/next/features/settings/ext-providers-api';
import ExtSyncLine from '@/next/features/settings/ext-providers-sync';
import type { IPersonSync } from '@/next/features/settings/person-sync-api';
import { Group, Row } from '@/next/features/settings/rows';
import { t } from '@/next/i18n';
import { formatAgoFull } from '@/next/i18n/format';
import Icon from '@/next/ui/icon';

interface IPersonSyncGroupProps {
  /** The machine's name; '' while it is not known. */
  name: string;
  sync: IPersonSync;
  onOpenAccounts: () => void;
  onOpenConnections: () => void;
  onMemory: (on: boolean) => Promise<string | null>;
  onMemoryNow: () => Promise<string | null>;
}

/** «On · the machine's words · last sync · did not come», in one line. */
const hintOf = (sync: IExtSync): string => {
  const left = sync.here.length + sync.waiting.length;
  return [
    // The words of a sync begin with whether it is on; a refusal or a hub away say only why.
    sync.state === 'ok' || sync.state === 'off'
      ? null
      : t(sync.on ? 'next.personSync.on' : 'next.personSync.off'),
    sync.message.replace(/\.$/, ''),
    sync.on && sync.at > 0
      ? t('next.extProviders.sync.at', { when: formatAgoFull(sync.at, sync.readAt) }).replace(/\.$/, '')
      : null,
    left > 0 ? t('next.extProviders.sync.left', { n: left }) : null,
  ]
    .filter(Boolean)
    .join(' · ');
};

const SyncRow = ({
  label,
  sync,
  action,
  open,
  onAction,
}: {
  label: string;
  sync: IExtSync;
  action: string;
  open?: boolean;
  onAction: () => void;
}) => (
  <Row type="link" label={label} hint={hintOf(sync)}>
    <button
      type="button"
      className="hx-set__link"
      aria-label={`${label}: ${action}`}
      aria-expanded={open}
      onClick={onAction}
    >
      {action}
      <Icon name={open === undefined ? 'chevron-right' : 'chevron-down'} size="sm" />
    </button>
  </Row>
);

const PersonSyncGroup = ({
  name,
  sync,
  onOpenAccounts,
  onOpenConnections,
  onMemory,
  onMemoryNow,
}: IPersonSyncGroupProps) => {
  const [open, setOpen] = useState(false);
  if (!sync.accounts && !sync.connections && !sync.memory) return null;
  return (
    <>
      <Group
        title={name === '' ? t('next.personSync.title') : t('next.personSync.titleOf', { name })}
        foot={t('next.personSync.foot')}
      >
        {sync.accounts && (
          <SyncRow
            label={t('next.personSync.accountsRow')}
            sync={sync.accounts}
            action={t('next.personSync.open')}
            onAction={onOpenAccounts}
          />
        )}
        {sync.connections && (
          <SyncRow
            label={t('next.personSync.connectionsRow')}
            sync={sync.connections}
            action={t('next.personSync.open')}
            onAction={onOpenConnections}
          />
        )}
        {sync.memory && (
          <SyncRow
            label={t('next.personSync.memoryRow')}
            sync={sync.memory}
            action={t('next.personSync.list')}
            open={open}
            onAction={() => setOpen((was) => !was)}
          />
        )}
      </Group>
      {open && sync.memory && (
        <ExtSyncLine
          title={t('next.personSync.memory')}
          sync={sync.memory}
          onSync={onMemory}
          onSyncNow={onMemoryNow}
        />
      )}
    </>
  );
};

export default PersonSyncGroup;
