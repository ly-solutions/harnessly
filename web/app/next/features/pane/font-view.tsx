// A font file as a specimen (.hx-font): the text the person types in it at several sizes, the alphabet and the digits.
// The font is read through the chat and loaded under a name of its own (styles/pane.css names it), so it never
// replaces one of the app's; one specimen is on screen at a time.
import { useEffect, useState } from 'react';
import { t } from '@/next/i18n';
import type { ConvId, MachineId } from '@/next/protocol/v2';
import FileFailed from '@/next/features/pane/file-failed';
import { askFile, fileBytes, faultOf, type TFileFault } from '@/next/features/pane/file-fault';

const SIZES = [12, 16, 24, 36, 56] as const;
const FAMILY = 'hx-specimen';

interface IFontViewProps {
  machine: MachineId;
  conv: ConvId;
  path: string;
  href: string;
  name: string;
}

const FontView = ({ machine, conv, path, href, name }: IFontViewProps) => {
  const [ready, setReady] = useState(false);
  const [failed, setFailed] = useState<TFileFault | null>(null);
  const [attempt, setAttempt] = useState(0);
  const [sample, setSample] = useState(() => t('next.font.sample'));
  useEffect(() => {
    let alive = true;
    let face: FontFace | null = null;
    askFile(href)
      .then((res) => fileBytes(res))
      .then((bytes) => {
        face = new FontFace(FAMILY, bytes);
        return face.load();
      })
      .then((loaded) => {
        if (!alive) return;
        document.fonts.add(loaded);
        setReady(true);
      })
      .catch((failure: unknown) => {
        if (alive) setFailed(faultOf(failure));
      });
    return () => {
      alive = false;
      if (face) document.fonts.delete(face);
    };
  }, [href, attempt]);
  if (failed !== null)
    return (
      <FileFailed
        machine={machine}
        conv={conv}
        path={path}
        fault={failed}
        title={t('next.font.failed')}
        saveHref={href}
        onRetry={() => {
          setFailed(null);
          setAttempt((n) => n + 1);
        }}
      />
    );
  return (
    <div className="hx-font" data-ready={ready || undefined} aria-busy={!ready}>
      <input
        className="hx-font__field"
        value={sample}
        onChange={(event) => setSample(event.target.value)}
        aria-label={t('next.font.field', { name })}
      />
      {SIZES.map((size) => (
        <div key={size} className="hx-font__line">
          <span className="hx-font__size">{size}</span>
          <span className="hx-font__text" data-size={size}>
            {sample || t('next.font.sample')}
          </span>
        </div>
      ))}
      <div className="hx-font__glyphs">
        <p>ABCDEFGHIJKLMNOPQRSTUVWXYZ</p>
        <p>abcdefghijklmnopqrstuvwxyz</p>
        <p>АБВГДЕЁЖЗИЙКЛМНОПРСТУФХЦЧШЩЪЫЬЭЮЯ</p>
        <p>абвгдеёжзийклмнопрстуфхцчшщъыьэюя</p>
        <p>0123456789 ₽ $ € % &amp; @ « » — ! ?</p>
      </div>
    </div>
  );
};

export default FontView;
