// What follows the person to the machine the page has open, read when Settings → Machines opens. A machine that says
// nothing of it (a runtime of before, one in no hub) has no such group.
import { useEffect, useState } from 'react';
import {
  loadPersonSync,
  syncMcpNow,
  syncMemoryNow,
  syncOutcome,
  syncSettingsNow,
  turnMcpSync,
  turnMemorySync,
  turnSettingsSync,
  type IPersonSync,
} from '@/next/features/settings/person-sync-api';
import PersonSyncGroup from '@/next/features/settings/person-sync-group';
import type { MachineId } from '@/next/protocol/v2';
import { goTo, ROUTE } from '@/next/routes/routes';

const PersonSync = ({ machine, name }: { machine: MachineId; name: string }) => {
  const [read, setRead] = useState<{ machine: MachineId; sync: IPersonSync } | null>(null);
  useEffect(() => {
    let live = true;
    void loadPersonSync(machine).then((sync) => {
      if (live) setRead(sync ? { machine, sync } : null);
    });
    return () => {
      live = false;
    };
  }, [machine]);
  if (read?.machine !== machine) return null;
  const took = async (
    part: 'mcp' | 'memory' | 'settings',
    res: ReturnType<typeof syncMemoryNow>,
  ): Promise<string | null> => {
    const got = syncOutcome(await res);
    if ('error' in got) return got.error;
    setRead((now) => (now?.machine === machine ? { machine, sync: { ...now.sync, [part]: got.sync } } : now));
    return null;
  };
  return (
    <PersonSyncGroup
      name={name}
      sync={read.sync}
      onOpenAccounts={() => goTo({ kind: ROUTE.settings, section: 'models', item: 'providers' })}
      onOpenConnections={() => goTo({ kind: ROUTE.settings, section: 'connections' })}
      onMcp={(on) => took('mcp', turnMcpSync(machine, on))}
      onMcpNow={() => took('mcp', syncMcpNow(machine))}
      onMemory={(on) => took('memory', turnMemorySync(machine, on))}
      onMemoryNow={() => took('memory', syncMemoryNow(machine))}
      onSettings={(on) => took('settings', turnSettingsSync(machine, on))}
      onSettingsNow={() => took('settings', syncSettingsNow(machine))}
    />
  );
};

export default PersonSync;
