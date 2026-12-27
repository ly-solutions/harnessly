// The checks of a machine on its pages: read when the page opens, and the fixes behind their buttons.
import { useEffect, useState } from 'react';
import {
  browserChecks,
  fixableTogether,
  fixMachineCheck,
  loadMachineChecks,
  type IMachineCheck,
} from '@/next/features/settings/machine-checks';
import { t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';
import { patchBundle, useSettingsBundle } from '@/next/stores/settings-bundle';
import { toast } from '@/next/ui/toast';
import { writeClipboard } from '@/next/core/clipboard';

/** «Проверка машины»: the machine's checks and this browser's, read when the page opens; empty until they come. */
export const useMachineChecks = (machine: MachineId) => {
  const bundle = useSettingsBundle(machine);
  const [read, setRead] = useState<{ machine: MachineId; value: readonly IMachineCheck[] } | null>(null);
  const [browser, setBrowser] = useState<IMachineCheck[]>([]);
  const [fixing, setFixing] = useState<string | null>(null);
  useEffect(() => {
    let live = true;
    void loadMachineChecks(machine).then((value) => {
      if (live && value) {
        patchBundle(machine, { checks: value });
        setRead({ machine, value });
      }
    });
    void browserChecks().then((value) => {
      if (live) setBrowser(value);
    });
    return () => {
      live = false;
    };
  }, [machine]);
  const serverChecks = read?.machine === machine ? read.value : (bundle?.checks ?? []);
  const checks = [...serverChecks, ...browser];
  // Pessimistic: the row goes when the machine says the check passes now. `explicit`: the check's own button was pressed.
  const fix = async (id: string, explicit = true) => {
    setFixing(id);
    const res = await fixMachineCheck(machine, id, explicit);
    setFixing(null);
    if (!res.ok) {
      toast(res.error || t('next.settings.checks.fixFailed'), { tone: 'error' });
      return;
    }
    const next = res.checks;
    patchBundle(machine, { checks: next });
    setRead({ machine, value: next });
    if (next.find((c) => c.id === id)?.ok) toast(t('next.settings.checks.fixed'));
  };
  const copy = (command: string) => {
    void writeClipboard(command).then(
      () => toast(t('next.settings.checks.copied')),
      () => toast(t('next.shellData.noClipboard'), { tone: 'error' }),
    );
  };
  /** «Fix all» presses no button of a check: a fix of the installation's own is left to the person. */
  const fixAll = async () => {
    for (const c of fixableTogether(checks)) await fix(c.id, false);
  };
  return { checks, fixing, fix, fixAll, copy };
};
