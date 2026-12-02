import { useState, type FormEvent } from 'react';
import type { ICliAccount } from '@/next/features/connections/cli-api';
import { FormError, SetButton } from '@/next/features/settings/rows';
import { t } from '@/next/i18n';

interface ICliManageProps {
  account: ICliAccount;
  onCheck: (id: string) => Promise<string | null>;
  onLogin: (id: string, input: { host: string; token: string }) => Promise<string | null>;
}

const label = (key: string) => t(`next.connections.accounts.${key}`);

const defaultHostFor = (account: ICliAccount): string => {
  if (account.host) return account.host;
  return account.id === 'gh' ? 'github.com' : 'gitlab.com';
};

export const CliManage = ({ account, onCheck, onLogin }: ICliManageProps) => {
  const [busy, setBusy] = useState<'check' | 'login' | null>(null);
  const [loginOpen, setLoginOpen] = useState(false);
  const [host, setHost] = useState(() => defaultHostFor(account));
  const [token, setToken] = useState('');
  const [error, setError] = useState<string | null>(null);

  const check = async () => {
    setBusy('check');
    setError(null);
    const err = await onCheck(account.id);
    if (err) setError(err);
    setBusy(null);
  };

  const submit = async (e?: FormEvent) => {
    e?.preventDefault();
    if (!token.trim()) return;
    setBusy('login');
    setError(null);
    const err = await onLogin(account.id, { host: host.trim(), token });
    setBusy(null);
    if (err) {
      setError(err);
      return;
    }
    setToken('');
    setLoginOpen(false);
  };

  return (
    <div className="hx-ca-cli">
      <div className="hx-ca-cli__bar">
        <SetButton tone="ghost" icon="refresh-cw" disabled={busy !== null} onClick={() => void check()}>
          {label('cliCheck')}
        </SetButton>
        {account.canLogin && (
          <SetButton
            tone={account.state === 'ok' ? 'ghost' : 'primary'}
            icon="key-round"
            disabled={busy !== null}
            onClick={() => {
              setError(null);
              setHost(defaultHostFor(account));
              setLoginOpen((open) => !open);
            }}
          >
            {label('cliSignIn')}
          </SetButton>
        )}
      </div>
      {loginOpen && (
        <form className="hx-ca-cli__form" onSubmit={(e) => void submit(e)}>
          <label className="hx-ca-cli__field">
            <span>{label('cliHost')}</span>
            <input
              className="hx-set__input"
              type="text"
              value={host}
              onChange={(e) => setHost(e.target.value)}
              placeholder={defaultHostFor(account)}
              disabled={busy !== null}
              autoComplete="off"
            />
          </label>
          <label className="hx-ca-cli__field">
            <span>{label('cliToken')}</span>
            <input
              className="hx-set__input"
              type="password"
              value={token}
              onChange={(e) => setToken(e.target.value)}
              placeholder="glpat-... / ghp_..."
              disabled={busy !== null}
              autoComplete="off"
              required
            />
          </label>
          <div className="hx-ca-cli__actions">
            <SetButton tone="primary" disabled={busy !== null || !token.trim()} onClick={() => void submit()}>
              {label('cliSignInSubmit')}
            </SetButton>
            <SetButton tone="ghost" disabled={busy !== null} onClick={() => setLoginOpen(false)}>
              {t('next.connections.cancel')}
            </SetButton>
          </div>
        </form>
      )}
      {error && <FormError>{error}</FormError>}
    </div>
  );
};

export default CliManage;
