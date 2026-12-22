// Where the settings of the machine come from, read when Settings opens and whenever the machine says its settings moved.
import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react';
import { refusalOf } from '@/next/bindings/settings-changes';
import { useSettingsTick } from '@/next/bindings/settings-watch';
import {
  loadSettingPlaces,
  putSettingPlace,
  type TPlace,
  type TSettingPlaces,
} from '@/next/features/settings/places-api';
import { SettingPlacesProvider } from '@/next/features/settings/setting-place';
import type { MachineId } from '@/next/protocol/v2';
import { toast } from '@/next/ui/toast';

interface ISettingPlacesSourceProps {
  machine: MachineId;
  children: ReactNode;
}

const SettingPlacesSource = ({ machine, children }: ISettingPlacesSourceProps) => {
  const [read, setRead] = useState<{ machine: MachineId; places: TSettingPlaces } | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);
  const tick = useSettingsTick(machine);
  useEffect(() => {
    let live = true;
    void loadSettingPlaces(machine).then((places) => {
      if (live && places) setRead({ machine, places });
    });
    return () => {
      live = false;
    };
  }, [machine, tick, attempt]);
  const onPut = useCallback(
    (key: string, to: TPlace) => {
      setBusy(key);
      void putSettingPlace(machine, key, to).then((res) => {
        setBusy(null);
        const refused = refusalOf(res);
        if (refused !== null) toast(refused, { tone: 'error' });
        setAttempt((n) => n + 1);
      });
    },
    [machine],
  );
  const places = read?.machine === machine ? read.places : null;
  const value = useMemo(() => ({ places: places ?? {}, busy, onPut }), [places, busy, onPut]);
  return <SettingPlacesProvider value={value}>{children}</SettingPlacesProvider>;
};

export default SettingPlacesSource;
