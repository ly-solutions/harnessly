// The designs' part of a machine's page in Settings: which engine new designs get on this machine and which tools it
// has. Designs work on the built-in engine with any account; the vendor's engine is the person's choice, added with one
// command in a terminal. The page reads the machine again when the person comes back to it, so running the command needs
// no reload.
import { useEffect } from 'react';
import { useMachineInstall } from '@/next/bindings/use-machine-install';
import { fetchEngine, type IDesignEngine } from '@/next/features/designly/api';
import CopyCommand from '@/next/features/settings/copy-command';
import { Group, Row, SetButton } from '@/next/features/settings/rows';
import { t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';
import { patchBundleDesign, useSettingsBundle } from '@/next/stores/settings-bundle';

/** The machine's engine: what the hub kept of it at once, then the machine's own answer (all a runtime without a hub
 *  has). Null until one of them is there. */
export const useDesignEngine = (machine: MachineId): IDesignEngine | null => {
  const bundle = useSettingsBundle(machine);
  useEffect(() => {
    const abort = new AbortController();
    const load = () => {
      fetchEngine(machine, abort.signal).then(
        (value) => patchBundleDesign(machine, value),
        // The machine did not say: what the hub kept stays.
        () => undefined,
      );
    };
    load();
    const onFocus = () => {
      if (!document.hidden) load();
    };
    window.addEventListener('focus', onFocus);
    document.addEventListener('visibilitychange', onFocus);
    return () => {
      abort.abort();
      window.removeEventListener('focus', onFocus);
      document.removeEventListener('visibilitychange', onFocus);
    };
  }, [machine]);
  return bundle?.designEngine ?? null;
};

const ENGINE_LABEL = {
  own: 'next.settings.design.own',
  vendor: 'next.settings.design.vendor',
  file: 'next.settings.design.file',
} as const satisfies Record<IDesignEngine['source'], string>;

const engineHint = (engine: IDesignEngine): string | undefined => {
  if (engine.source === 'own') return t('next.settings.design.ownHint');
  if (engine.source === 'vendor' && engine.release)
    return t('next.settings.design.vendorHint', { release: engine.release });
  return undefined;
};

const toolState = (on: boolean) => t(on ? 'next.settings.design.installed' : 'next.settings.design.missing');

export const DesignPage = ({ machine, engine }: { machine: MachineId; engine: IDesignEngine }) => {
  const installer = useMachineInstall(machine);
  const installTool = (id: 'chrome' | 'ffmpeg') =>
    void installer.install(`install:${id}`, {
      onDone: () => {
        void fetchEngine(machine)
          .then((value) => patchBundleDesign(machine, value))
          .catch(() => undefined);
      },
    });
  return (
    <>
      <Group title={t('next.settings.design.engine')}>
        <Row type="link" label={t(ENGINE_LABEL[engine.source])} hint={engineHint(engine)}>
          {null}
        </Row>
        {engine.source !== 'file' && engine.fetch && (
          <>
            <Row
              type="link"
              label={t(
                engine.source === 'vendor'
                  ? 'next.settings.design.upstreamUpdate'
                  : 'next.settings.design.upstream',
              )}
              hint={t('next.settings.design.upstreamHint')}
            >
              {null}
            </Row>
            <div className="hx-set__row">
              <CopyCommand command={engine.fetch} />
            </div>
          </>
        )}
      </Group>
      <Group title={t('next.settings.design.tools')}>
        <Row type="link" label={t('next.settings.design.chrome')} hint={t('next.settings.design.chromeHint')}>
          {engine.chrome ? (
            <span className="hx-set__row-hint">{toolState(true)}</span>
          ) : (
            <SetButton
              tone="primary"
              icon="download"
              busy={installer.installing.has('install:chrome')}
              onClick={() => installTool('chrome')}
            >
              {installer.installing.has('install:chrome')
                ? t('next.settings.installing')
                : t('next.settings.install')}
            </SetButton>
          )}
        </Row>
        <Row type="link" label={t('next.settings.design.ffmpeg')} hint={t('next.settings.design.ffmpegHint')}>
          {engine.ffmpeg ? (
            <span className="hx-set__row-hint">{toolState(true)}</span>
          ) : (
            <SetButton
              tone="primary"
              icon="download"
              busy={installer.installing.has('install:ffmpeg')}
              onClick={() => installTool('ffmpeg')}
            >
              {installer.installing.has('install:ffmpeg')
                ? t('next.settings.installing')
                : t('next.settings.install')}
            </SetButton>
          )}
        </Row>
      </Group>
    </>
  );
};
