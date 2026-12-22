import { useEffect, useRef, useState } from 'react';
import { showModel } from '@/next/offline/model';
import { limit } from '@/next/offline/storage';
import { copyWriter } from '@/next/offline/client';
import { t } from '@/next/i18n';
import type { ConvId, MachineId } from '@/next/protocol/v2';
import FileFailed from '@/next/features/pane/file-failed';
import { askFile, faultOf, type TFileFault } from '@/next/features/pane/file-fault';

// A 3D model in the pane, turned with the pointer.
export default function ModelView({
  src,
  path,
  machine,
  conv,
  saveHref,
}: {
  src: string;
  path: string;
  machine: MachineId;
  conv: ConvId;
  saveHref: string;
}) {
  const ref = useRef<HTMLCanvasElement>(null);
  const [failure, setFailure] = useState<TFileFault | null>(null);
  const [attempt, setAttempt] = useState(0);
  const [ready, setReady] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    const canvas = ref.current;
    if (!canvas) return;
    const write = copyWriter();
    async function load(canvas: HTMLCanvasElement) {
      const response = await askFile(src, { signal: controller.signal });
      const body = await response.blob();
      if (controller.signal.aborted) return;
      await showModel(body, canvas, controller.signal);
      if (!controller.signal.aborted) setReady(true);
      if (!controller.signal.aborted && !response.redirected && body.size <= limit)
        void write?.(['file', machine, conv, path], path.split('/').pop() ?? path, 'model', body).catch(
          () => undefined,
        );
    }
    void load(canvas).catch((e: unknown) => {
      if (!controller.signal.aborted) setFailure(faultOf(e));
    });
    return () => controller.abort();
  }, [src, path, machine, conv, attempt]);
  if (failure !== null)
    return (
      <FileFailed
        machine={machine}
        conv={conv}
        path={path}
        fault={failure}
        title={t('next.pdf.broken')}
        saveHref={saveHref}
        onRetry={() => {
          setFailure(null);
          setAttempt((n) => n + 1);
        }}
      />
    );
  return (
    <>
      {!ready && <span className="hx-sk hx-plan__sk" role="status" aria-label={t('next.pdf.opening')} />}
      <canvas ref={ref} aria-label={path} style={{ width: '100%', height: '100%', minHeight: 240 }} />
    </>
  );
}
