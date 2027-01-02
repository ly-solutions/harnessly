// Settings → «Приложение» (only in Harnessly Desktop): the servers the desktop shows, each with its proxy, a form to
// connect one more, whether the sidebar is shared by all servers, and where the agent's browser runs. Everything here
// is the desktop's own: it is read from the shell (`desktop.call` op `state`, then the `desktop.state` event) and
// changed through `desktop.call`; a refused call says why under what was pressed.
import { useCallback, useEffect, useId, useState } from 'react';
import { askConfirm } from '@/next/features/app-views/confirm';
import {
  addArgs,
  DEFAULT_SSH_PORT,
  EMPTY_PROXY,
  errorText,
  proxyArgs,
  readDesktopState,
  serverWhere,
  STATE_TONE,
  type IAddDraft,
  type IDesktopComputer,
  type IDesktopServer,
  type IDesktopState,
  type IProxyDraft,
  type TAgentBrowser,
  type TDesktopServerType,
  type TSidebarMode,
} from '@/next/features/settings/desktop-app';
import { FormError, Group, Note, Row, SegControl, SegRow, SetButton } from '@/next/features/settings/rows';
import { t } from '@/next/i18n';
import { nativeShell, nativeShellNow, type INativeShell } from '@/next/lib/native/native';
import Icon from '@/next/ui/icon';
import LoadFailed from '@/next/ui/load-failed';

const k = (key: string) => `next.settings.desktop.${key}`;

const TYPE_ICON: Record<TDesktopServerType, string> = { remote: 'globe', local: 'monitor', ssh: 'terminal' };

/** The shell when it can run the desktop's ops; null while it answers, false in a browser. */
export const useDesktopShell = (): INativeShell | null | false => {
  const [shell, setShell] = useState<INativeShell | null | false>(() => {
    const now = nativeShellNow();
    return now?.has('desktop.call') ? now : null;
  });
  useEffect(() => {
    let live = true;
    void nativeShell().then((s) => {
      if (live) setShell(s?.has('desktop.call') ? s : false);
    });
    return () => {
      live = false;
    };
  }, []);
  return shell;
};

interface IFieldProps {
  label: string;
  value: string;
  placeholder?: string;
  type?: 'text' | 'password' | 'url';
  mono?: boolean;
  disabled?: boolean;
  onChange: (value: string) => void;
}

const Field = ({
  label,
  value,
  placeholder,
  type = 'text',
  mono = false,
  disabled,
  onChange,
}: IFieldProps) => (
  <label className="hx-create__f">
    <span className="hx-create__l">{label}</span>
    <input
      className={mono ? 'hx-set__input hx-set__input--mono' : 'hx-set__input'}
      type={type}
      value={value}
      placeholder={placeholder}
      autoComplete="off"
      spellCheck={false}
      disabled={disabled}
      onChange={(e) => onChange(e.target.value)}
    />
  </label>
);

const ProxyFields = ({
  value,
  hasPassword = false,
  disabled,
  onChange,
}: {
  value: IProxyDraft;
  hasPassword?: boolean;
  disabled?: boolean;
  onChange: (next: IProxyDraft) => void;
}) => (
  <>
    <Field
      label={t(k('proxyUrl'))}
      value={value.url}
      placeholder={t(k('proxyUrlPlaceholder'))}
      mono
      disabled={disabled}
      onChange={(url) => onChange({ ...value, url })}
    />
    <Field
      label={t(k('proxyUser'))}
      value={value.username}
      disabled={disabled}
      onChange={(username) => onChange({ ...value, username })}
    />
    <Field
      label={t(k('proxyPassword'))}
      type="password"
      value={value.password}
      placeholder={hasPassword ? t(k('proxyPasswordSaved')) : undefined}
      disabled={disabled}
      onChange={(password) => onChange({ ...value, password })}
    />
    <Field
      label={t(k('proxyBypass'))}
      value={value.bypass}
      placeholder="*.corp, 10.0.0.0/8"
      mono
      disabled={disabled}
      onChange={(bypass) => onChange({ ...value, bypass })}
    />
    <p className="hx-set__row-hint">{t(k('proxyHint'))}</p>
  </>
);

type TRun = (key: string, op: string, args: Record<string, unknown>) => Promise<boolean>;

interface IServerRowProps {
  server: IDesktopServer;
  active: boolean;
  busy: ReadonlySet<string>;
  error: string | null;
  run: TRun;
}

const ServerRow = ({ server, active, busy, error, run }: IServerRowProps) => {
  const [proxyOpen, setProxyOpen] = useState(false);
  const [draft, setDraft] = useState<IProxyDraft>(EMPTY_PROXY);
  const proxyBusy = busy.has(`proxy:${server.id}`);
  const openProxy = () => {
    if (!proxyOpen) {
      const p = server.proxy;
      setDraft(p ? { url: p.url, username: p.username, password: '', bypass: p.bypass } : EMPTY_PROXY);
    }
    setProxyOpen((v) => !v);
  };
  const saveProxy = (proxy: IProxyDraft | null) =>
    void run(`proxy:${server.id}`, 'server.proxy', {
      server: server.id,
      proxy: proxy ? proxyArgs(proxy) : null,
    }).then((ok) => ok && setProxyOpen(false));
  const remove = async () => {
    const yes = await askConfirm(t(k('removeTitle')), t(k('removeConfirm'), { name: server.name }));
    if (yes) await run(`remove:${server.id}`, 'server.remove', { server: server.id });
  };
  const where = serverWhere(server);
  const via = server.proxy ? t(k('via'), { url: server.proxy.url }) : '';
  return (
    <>
      <div className="hx-set__row" data-server={server.id}>
        <span className="hx-set__pm2-lg" aria-hidden="true">
          <Icon name={TYPE_ICON[server.type]} size="sm" />
        </span>
        <div className="hx-set__row-text">
          <span className="hx-set__row-label">{server.name}</span>
          <span className="hx-set__row-hint">{[where, via].filter(Boolean).join(' · ')}</span>
          <span className="hx-set__st" data-tone={STATE_TONE[server.state]}>
            <i />
            {[t(k(`state.${server.state}`)), server.error].filter(Boolean).join(' · ')}
          </span>
        </div>
        <div className="hx-key-form__row">
          {active ? (
            <span className="hx-set__rowgo-meta">{t(k('current'))}</span>
          ) : (
            <SetButton
              tone="ghost"
              busy={busy.has(`select:${server.id}`)}
              onClick={() => void run(`select:${server.id}`, 'select', { server: server.id })}
            >
              {t(k('open'))}
            </SetButton>
          )}
          {server.type === 'remote' && (
            <SetButton tone="ghost" icon={proxyOpen ? 'chevron-up' : 'chevron-down'} onClick={openProxy}>
              {t(k('proxy'))}
            </SetButton>
          )}
          <SetButton tone="danger" busy={busy.has(`remove:${server.id}`)} onClick={() => void remove()}>
            {t(k('remove'))}
          </SetButton>
        </div>
      </div>
      {(proxyOpen || error) && (
        <div className="hx-set__row">
          <div className="hx-set__row-text">
            {proxyOpen && (
              <div className="hx-key-form" data-state={proxyBusy ? 'busy' : undefined}>
                <ProxyFields
                  value={draft}
                  hasPassword={server.proxy?.hasPassword}
                  disabled={proxyBusy}
                  onChange={setDraft}
                />
                <div className="hx-key-form__row">
                  <SetButton
                    tone="primary"
                    busy={proxyBusy}
                    disabled={!draft.url.trim()}
                    onClick={() => saveProxy(draft)}
                  >
                    {t('next.settings.save')}
                  </SetButton>
                  {server.proxy && (
                    <SetButton tone="ghost" disabled={proxyBusy} onClick={() => saveProxy(null)}>
                      {t(k('noProxy'))}
                    </SetButton>
                  )}
                </div>
              </div>
            )}
            {error && <FormError>{error}</FormError>}
          </div>
        </div>
      )}
    </>
  );
};

const EMPTY_ADD: IAddDraft = {
  type: 'remote',
  url: '',
  host: '',
  user: '',
  port: '',
  name: '',
  proxy: EMPTY_PROXY,
};

const AddServer = ({ busy, error, run }: { busy: boolean; error: string | null; run: TRun }) => {
  const [draft, setDraft] = useState<IAddDraft>(EMPTY_ADD);
  const [proxyOpen, setProxyOpen] = useState(false);
  const set = (patch: Partial<IAddDraft>) => setDraft((d) => ({ ...d, ...patch }));
  const args = addArgs(draft);
  const submit = () => {
    if (!args) return;
    void run('add', 'server.add', args).then((ok) => {
      if (!ok) return;
      setDraft(EMPTY_ADD);
      setProxyOpen(false);
    });
  };
  return (
    <div className="hx-set__add-pnl">
      <SegControl
        label={t(k('type'))}
        value={draft.type}
        choices={[
          { value: 'remote', label: t(k('typeRemote')) },
          { value: 'local', label: t(k('thisComputer')) },
          { value: 'ssh', label: 'SSH' },
        ]}
        disabled={busy}
        onPick={(type) => set({ type })}
      />
      {draft.type === 'remote' && (
        <Field
          label={t(k('url'))}
          type="url"
          value={draft.url}
          placeholder="https://harnessly.example.com"
          mono
          disabled={busy}
          onChange={(url) => set({ url })}
        />
      )}
      {draft.type === 'ssh' && (
        <>
          <Field
            label={t(k('host'))}
            value={draft.host}
            placeholder="server.example.com"
            mono
            disabled={busy}
            onChange={(host) => set({ host })}
          />
          <Field
            label={t(k('user'))}
            value={draft.user}
            placeholder="ubuntu"
            mono
            disabled={busy}
            onChange={(user) => set({ user })}
          />
          <Field
            label={t(k('port'))}
            value={draft.port}
            placeholder={String(DEFAULT_SSH_PORT)}
            mono
            disabled={busy}
            onChange={(port) => set({ port })}
          />
          <p className="hx-set__row-hint">{t(k('sshHint'))}</p>
        </>
      )}
      <Field
        label={t(k('name'))}
        value={draft.name}
        placeholder={t(k('nameOptional'))}
        disabled={busy}
        onChange={(name) => set({ name })}
      />
      {draft.type === 'remote' && (
        <>
          <div className="hx-key-form__row">
            <SetButton
              tone="ghost"
              icon={proxyOpen ? 'chevron-up' : 'chevron-down'}
              onClick={() => setProxyOpen((v) => !v)}
            >
              {t(k('proxy'))}
            </SetButton>
          </div>
          {proxyOpen && (
            <ProxyFields value={draft.proxy} disabled={busy} onChange={(proxy) => set({ proxy })} />
          )}
        </>
      )}
      {error && <FormError>{error}</FormError>}
      <div className="hx-key-form__row">
        <SetButton tone="primary" icon="plus" busy={busy} disabled={!args} onClick={submit}>
          {t(k('connect'))}
        </SetButton>
      </div>
    </div>
  );
};

const setupHint = (computer: IDesktopComputer) => {
  if (computer.recovering) return t(k('computerReconnecting'));
  if (computer.missing.length) {
    const names = computer.missing.map((key) => t(k(`permission.${key}`)));
    return t(k('computerMissing'), { permissions: names.join(', ') });
  }
  if (computer.error) return t(k('computerFailed'), { error: computer.error });
  return t(k('computerStarting'));
};

const DesktopSection = () => {
  const shell = useDesktopShell();
  const [state, setState] = useState<IDesktopState | null>(null);
  const [failed, setFailed] = useState<string | null>(null);
  const [busy, setBusy] = useState<ReadonlySet<string>>(() => new Set());
  const [errors, setErrors] = useState<Readonly<Record<string, string>>>({});
  const [addOpen, setAddOpen] = useState(false);
  const addId = useId();

  const load = useCallback(() => {
    if (!shell) return;
    setFailed(null);
    shell.call('desktop.call', { op: 'state', args: {} }).then(
      (answer) => {
        const read = readDesktopState(answer);
        if (read) setState(read);
      },
      (e: unknown) => setFailed(errorText(e)),
    );
  }, [shell]);

  useEffect(() => {
    if (!shell) return;
    const off = shell.on('desktop.state', (payload) => {
      const read = readDesktopState(payload);
      if (read) setState(read);
    });
    load();
    return off;
  }, [shell, load]);

  const run: TRun = useCallback(
    async (key, op, args) => {
      if (!shell) return false;
      setBusy((b) => new Set(b).add(key));
      setErrors(({ [key]: _gone, ...rest }) => rest);
      try {
        const answer = await shell.call('desktop.call', { op, args });
        // Opening the options returns an acknowledgement, not a desktop state.
        if (op === 'control.options') return true;
        const read = readDesktopState(answer);
        if (read) setState(read);
        return true;
      } catch (e) {
        setErrors((all) => ({ ...all, [key]: errorText(e) }));
        return false;
      } finally {
        setBusy((b) => {
          const next = new Set(b);
          next.delete(key);
          return next;
        });
      }
    },
    [shell],
  );

  if (shell === false) return <Note>{t(k('onlyDesktop'))}</Note>;
  if (state === null) {
    return (
      <Group title={t(k('servers'))}>
        {failed === null ? (
          <div className="hx-set__empty">{t('next.settings.loading')}</div>
        ) : (
          <LoadFailed title={t('next.load.failed')} reason={failed} onRetry={load} />
        )}
      </Group>
    );
  }

  const computer = state.computer;
  const needsSetup =
    computer?.separate &&
    computer.enabled &&
    (computer.recovering || !computer.running || computer.missing.length > 0);
  const errorOf = (key: string) => errors[key] ?? null;
  // The choice stands at once when the desktop answers without its state (its event follows).
  const pick = (
    key: 'mode' | 'browser',
    op: string,
    patch: Pick<IDesktopState, 'mode'> | Pick<IDesktopState, 'browser'>,
  ) => run(key, op, patch).then((ok) => ok && setState((s) => (s ? { ...s, ...patch } : s)));
  const serverError = (id: string) =>
    errorOf(`select:${id}`) ?? errorOf(`remove:${id}`) ?? errorOf(`proxy:${id}`);

  return (
    <>
      <Group title={t(k('servers'))}>
        {state.servers.length === 0 && <div className="hx-set__empty">{t(k('noServers'))}</div>}
        {state.servers.map((server) => (
          <ServerRow
            key={server.id}
            server={server}
            active={state.active.server === server.id}
            busy={busy}
            error={serverError(server.id)}
            run={run}
          />
        ))}
        <button
          type="button"
          className="hx-set__row hx-set__rowgo"
          aria-expanded={addOpen}
          aria-controls={addId}
          onClick={() => setAddOpen((v) => !v)}
        >
          <span className="hx-set__pm2-lg">
            <Icon name="plus" size="sm" />
          </span>
          <div className="hx-set__row-text">
            <span className="hx-set__row-label">{t(k('addTitle'))}</span>
          </div>
          <span className="hx-set__rowgo-meta">
            <Icon name={addOpen ? 'chevron-up' : 'chevron-down'} size="sm" />
          </span>
        </button>
      </Group>
      {addOpen && (
        <div id={addId}>
          <AddServer busy={busy.has('add')} error={errorOf('add')} run={run} />
        </div>
      )}

      <Group>
        <SegRow<TSidebarMode>
          label={t(k('sidebar'))}
          hint={t(k('sidebarHint'))}
          value={state.mode}
          choices={[
            { value: 'shared', label: t(k('sidebarShared')) },
            { value: 'own', label: t(k('sidebarOwn')) },
          ]}
          busy={busy.has('mode')}
          onPick={(mode) => void pick('mode', 'sidebar.mode', { mode })}
        />
        <SegRow<TAgentBrowser>
          label={t(k('browser'))}
          hint={t(k('browserHint'))}
          value={state.browser}
          choices={[
            { value: 'local', label: t(k('thisComputer')) },
            { value: 'remote', label: t(k('browserRemote')) },
          ]}
          busy={busy.has('browser')}
          onPick={(browser) => void pick('browser', 'browser', { browser })}
        />
        {state.controlOptions && (
          <div className="hx-set__row">
            <SetButton
              tone="ghost"
              busy={busy.has('control.options')}
              disabled={busy.has('control.options')}
              onClick={() => void run('control.options', 'control.options', {})}
            >
              {t(k('controlOptions'))}
            </SetButton>
          </div>
        )}
      </Group>
      {errorOf('control.options') && <FormError>{errorOf('control.options')}</FormError>}
      {(errorOf('mode') ?? errorOf('browser')) && (
        <FormError>{errorOf('mode') ?? errorOf('browser')}</FormError>
      )}
      {computer?.available && (
        <Group>
          {needsSetup ? (
            <Row type="link" label={t(k('computer'))} hint={setupHint(computer)}>
              <SetButton
                tone="ghost"
                disabled={busy.has('computer')}
                onClick={() => void run('computer', 'computer', { enabled: false })}
              >
                {t(k('computerDisable'))}
              </SetButton>
              {state.controlOptions && (
                <SetButton
                  tone="primary"
                  disabled={busy.has('control.options') || busy.has('computer')}
                  onClick={() => void run('control.options', 'control.options', { page: 'access' })}
                >
                  {t(k('computerSetup'))}
                </SetButton>
              )}
            </Row>
          ) : (
            <SegRow<'on' | 'off'>
              label={t(k('computer'))}
              hint={t(k(computer.error ? 'computerFailed' : 'computerHint'), {
                error: computer.error ?? '',
              })}
              value={computer.enabled ? 'on' : 'off'}
              choices={[
                { value: 'off', label: t(k('computerOff')) },
                { value: 'on', label: t(k('computerOn')) },
              ]}
              busy={busy.has('computer')}
              onPick={(v) => void run('computer', 'computer', { enabled: v === 'on' })}
            />
          )}
        </Group>
      )}
      {errorOf('computer') && <FormError>{errorOf('computer')}</FormError>}
    </>
  );
};

export default DesktopSection;
