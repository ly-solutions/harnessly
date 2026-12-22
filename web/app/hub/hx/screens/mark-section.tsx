// «Логотип» in the organization's settings: the mark the hub and the chats of its machines show in place of harnessly's,
// and the icon of their browser tab. The picked picture is drawn into a small square PNG here; the hub takes nothing else.
import { useRef, useState } from 'react';

import { orgErrorText } from '../../org/api/errors';
import { useOrg } from '../../org/context';
import { Logo } from '../shell';
import { Btn } from '../ui';
import { markOfFile } from './mark-file';

export const MarkSection = () => {
  const { api, shell, refreshShell } = useOrg();
  const input = useRef<HTMLInputElement>(null);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState<string | null>(null);
  const mark = shell.org.markUrl;
  const save = async (make: () => Promise<string>) => {
    if (busy) return;
    setBusy(true);
    setFailed(null);
    try {
      const value = await make().catch(() => null);
      if (value === null) {
        setFailed('Картинка не открылась. Выберите файл PNG, SVG, JPG или WebP.');
        return;
      }
      await api.setMark(shell.org.slug, value);
      refreshShell();
    } catch (e) {
      setFailed(orgErrorText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      <h2 className="hd-sech" data-sec="mark">
        Логотип
        <span className="mut2 sm">Виден в хабе и в чатах на машинах организации.</span>
      </h2>
      <div className="t-card viz-card dash-tile hd-card flat">
        <div className="set" data-busy={busy ? 'true' : undefined}>
          <div style={{ display: 'flex', alignItems: 'center', gap: 12 }}>
            <span className="hx-brand__mark hx-brand__mark--logo">
              <Logo mark={mark} />
            </span>
            <div>
              <div className="hd-t">{mark ? 'Свой логотип' : 'Логотип harnessly'}</div>
              <div className="hd-d">
                Квадратная картинка PNG, SVG, JPG или WebP. Открытые чаты покажут её после обновления
                страницы.
              </div>
            </div>
          </div>
          <div style={{ display: 'flex', gap: 8 }}>
            {mark && (
              <Btn className="hd-btn" size="sm" disabled={busy} onClick={() => void save(async () => '')}>
                Убрать
              </Btn>
            )}
            <Btn className="hd-btn" size="sm" busy={busy} onClick={() => input.current?.click()}>
              {mark ? 'Заменить' : 'Выбрать файл'}
            </Btn>
            <input
              ref={input}
              type="file"
              accept="image/png,image/svg+xml,image/jpeg,image/webp"
              aria-label="Файл логотипа"
              hidden
              onChange={(e) => {
                const file = e.target.files?.[0];
                e.target.value = '';
                if (file) void save(() => markOfFile(file));
              }}
            />
          </div>
        </div>
      </div>
      {failed && (
        <p className="mut sm" role="alert" style={{ marginTop: 8 }}>
          {failed}
        </p>
      )}
    </>
  );
};
