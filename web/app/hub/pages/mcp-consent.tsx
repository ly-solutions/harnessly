import { useEffect, useState } from 'react';

import { Button } from '@kit';

import type { HubApi } from '../lib/api';
import { useApi } from '../lib/env';
import { errorText } from '../lib/errors';
import { t } from '../lib/i18n';
import { PlainPage } from '../ui/frame';
import { ListSkeleton, Msg, Note } from '../ui/parts';

type Grant = Awaited<ReturnType<HubApi['mcp']['show']>>;
const scopes = ['read', 'events', 'notify', 'prompt'] as const;

export const MCPConsent = ({ id }: { id: string }) => {
  const api = useApi();
  const [request, setRequest] = useState<Grant | null>(null);
  const [selected, setSelected] = useState<string[]>(['read']);
  const [busy, setBusy] = useState<'allow' | 'deny' | null>(null);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    let live = true;
    api.mcp.show(id).then(
      (grant) => {
        if (live) setRequest(grant);
      },
      (e: unknown) => {
        if (live) setError(errorText(e));
      },
    );
    return () => {
      live = false;
    };
  }, [api, id]);

  const answer = async (allow: boolean) => {
    if (!request || busy) return;
    setBusy(allow ? 'allow' : 'deny');
    setError(null);
    try {
      const result = await api.mcp.decide(id, request.account, allow, allow ? selected : []);
      window.location.replace(result.redirect);
    } catch (e) {
      setError(errorText(e));
      setBusy(null);
    }
  };

  return (
    <PlainPage title={t('mcp.title')}>
      {!request && !error && <ListSkeleton rows={3} />}
      {request && (
        <section className="hub-section">
          <h2 className="hub-section__t" style={{ overflowWrap: 'anywhere' }}>
            {t('mcp.destination', { client: request.client })}
          </h2>
          <Note>{t('mcp.account', { account: request.account })}</Note>
          {/^(localhost|127\.0\.0\.1|\[::1\]):/.test(request.client) && (
            <Msg tone="warn">{t('mcp.local')}</Msg>
          )}
          <div className="hub-list">
            {scopes
              .filter((scope) => request.scopes.includes(scope))
              .map((scope) => (
                <label key={scope} className="hub-item">
                  <span className="hub-item__head">
                    <input
                      type="checkbox"
                      checked={selected.includes(scope)}
                      disabled={scope === 'read' || !!busy}
                      onChange={() =>
                        setSelected((prev) =>
                          prev.includes(scope) ? prev.filter((v) => v !== scope) : [...prev, scope],
                        )
                      }
                    />
                    <span style={{ whiteSpace: 'normal' }}>{t(`mcp.${scope}`)}</span>
                  </span>
                </label>
              ))}
          </div>
          {selected.includes('prompt') && <Msg tone="warn">{t('mcp.risk')}</Msg>}
          <Note>
            {request.offline && t('mcp.offline') + ' '}
            {t('mcp.revoke')}
          </Note>
          <div className="hub-row">
            <Button
              appearance="primary"
              loading={busy === 'allow'}
              disabled={!!busy}
              onClick={() => void answer(true)}
            >
              {t('connect.allow')}
            </Button>
            <Button loading={busy === 'deny'} disabled={!!busy} onClick={() => void answer(false)}>
              {t('connect.deny')}
            </Button>
          </div>
        </section>
      )}
      {error && <Msg tone="danger">{error}</Msg>}
    </PlainPage>
  );
};
