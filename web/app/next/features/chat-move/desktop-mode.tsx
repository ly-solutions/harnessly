import { useEffect, useState } from 'react';
import { platformPath, runtimePath } from '@/next/core/net/machine';
import { t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';

interface Mode {
  device?: string;
  devices: { id: string; name: string; online: boolean; executor?: boolean }[];
}

const DesktopMode = ({
  machine,
  conversation,
  busy,
}: {
  machine: MachineId;
  conversation: string;
  busy: boolean;
}) => {
  const url = runtimePath(platformPath(`/desktop-mode/${encodeURIComponent(conversation)}`), machine);
  const [mode, setMode] = useState<Mode | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    const controller = new AbortController();
    fetch(url, { signal: controller.signal })
      .then(async (response) => {
        if (response.ok) {
          const loaded = (await response.json()) as Mode;
          if (!controller.signal.aborted) setMode(loaded);
        }
      })
      .catch(() => undefined);
    return () => controller.abort();
  }, [url]);

  if (!mode || (!mode.device && mode.devices.length === 0)) return null;

  const select = async (device: string) => {
    setSaving(true);
    setError('');
    try {
      const response = await fetch(url, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ device }),
      });
      const result = await response.json();
      if (!response.ok) throw new Error(result.error);
      setMode(result as Mode);
    } catch (failure) {
      setError(failure instanceof Error && failure.message ? failure.message : t('next.desktopMode.failed'));
    } finally {
      setSaving(false);
    }
  };

  return (
    <div>
      <label>
        {t('next.desktopMode.label')}{' '}
        <select
          className="hx-btn"
          value={mode.device ?? ''}
          disabled={busy || saving}
          onChange={(event) => void select(event.target.value)}
        >
          <option value="">{t('next.desktopMode.vm')}</option>
          {mode.device && !mode.devices.some((device) => device.id === mode.device) && (
            <option value={mode.device} disabled>
              {mode.device}
            </option>
          )}
          {mode.devices.map((device) => (
            <option key={device.id} value={device.id} disabled={!device.online || !device.executor}>
              {device.name}
            </option>
          ))}
        </select>
      </label>
      {error && <small role="alert">{error}</small>}
    </div>
  );
};

export default DesktopMode;
