import { useState } from 'react';

import { orgErrorText } from '../../../org/api/errors';
import { useNotifications } from '../../notifications';
import { Btn } from '../../ui';

/** Trust only. The administrator must never enter the owner's runtime as a side effect. */
export const TrustMachine = ({
  id,
  name,
  onTrusted,
}: {
  id: string;
  name: string;
  onTrusted: () => void;
}) => {
  const { api, refresh } = useNotifications();
  const [confirm, setConfirm] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const trust = async () => {
    if (busy) return;
    if (!confirm) {
      setConfirm(true);
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await api.trustMachine(id);
      onTrusted();
      refresh();
    } catch (e) {
      setError(orgErrorText(e));
      setBusy(false);
      refresh();
    }
  };
  return (
    <>
      {confirm && (
        <p className="sm" role="alert">
          Доверять «{name}»? Страница машины будет работать на адресе хаба с правами того, кто её откроет.
          Продолжайте, только если проверили узел и владельца.
        </p>
      )}
      {error && (
        <p role="alert" className="sm">
          {error}
        </p>
      )}
      <div className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
        <Btn variant="primary" size="sm" icon="shield-check" busy={busy} onClick={() => void trust()}>
          {confirm ? 'Доверять машине' : 'Подтвердить узел'}
        </Btn>
        {confirm && (
          <Btn
            variant="ghost"
            size="sm"
            disabled={busy}
            onClick={() => {
              setConfirm(false);
              setError(null);
            }}
          >
            Отмена
          </Btn>
        )}
      </div>
    </>
  );
};
