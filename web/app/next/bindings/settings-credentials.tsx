// The sign-in of an agent CLI on the Settings page: the login that runs on the machine (asked again while it waits for
// the person) and Codex's API key. A code and a key live in the card's field only until the request goes out; what stays
// here is the state of the login. Who is signed in is read from the agent's settings again once a login or a sign-out is
// done.
import { useCallback, useEffect, useRef, useState } from 'react';
import {
  cancelLogin,
  loadLogin,
  logoutAgent,
  putAgentKey,
  sendLoginCode,
  startLogin,
} from '@/next/features/accounts/api';
import type { LoginState, LoginVia } from '@/next/features/accounts/model';
import type { IAgentCredentials } from '@/next/features/settings/accounts-section';
import { t } from '@/next/i18n';
import { noteAgentAccount, refreshAgentAccounts, useMachineAccounts } from '@/next/stores/agent-accounts';
import type { LoginFlow, LoginStatus, MachineId, Provider } from '@/next/protocol/v2';
import type { AgentSettings } from '@/next/protocol/v2';
import { noteVoiceLogin } from '@/next/stores/voice-login';

const POLL_MS = 1500;
const IDLE: LoginState = { k: 'idle' };

/** What a refused request says, in the words of what the person does about it. */
const refusalText = (res: { r?: string; code?: string }, fallback: string): string => {
  if (res.r !== 'refused') return fallback;
  if (res.code === 'conflict') return t('next.login.busy');
  if (res.code === 'rate-limited') return t('next.login.rateLimited');
  if (res.code === 'unsupported') return t('next.login.unsupported');
  return fallback;
};

const failureOf = (flow: LoginFlow): string => {
  if (flow.reason === 'not-installed' && flow.detail)
    return t('next.login.installFailed', { why: flow.detail });
  return flow.reason ? t(`next.login.reason.${flow.reason}`) : t('next.login.failed');
};

/** The state the card shows for a flow; a finished one is `idle` (who is signed in comes from the settings). */
const loginOf = (flow: LoginFlow | null): LoginState => {
  if (!flow) return IDLE;
  if (flow.state === 'starting') return { k: 'starting', installing: flow.installing === true };
  if (flow.state === 'checking') return { k: 'checking' };
  if (flow.state === 'awaiting' && flow.url)
    return { k: 'waiting', url: flow.url, userCode: flow.userCode, asksCode: flow.input === 'code' };
  if (flow.state === 'failed') return { k: 'failed', reason: failureOf(flow) };
  if (flow.state === 'expired') return { k: 'failed', reason: t('next.login.expired') };
  return IDLE;
};
const isFinished = (flow: LoginFlow | null): boolean =>
  flow === null || ['done', 'failed', 'cancelled', 'expired'].includes(flow.state);

/** The login of a CLI on the machine as a card drives it. It belongs to the machine, not to this page: one that is on when
 *  the card opens (the page was reloaded, it was started on another screen) is taken up where it stands. `account` is one more sign-in of the CLI (its own home);
 *  `onChanged` is told once a login or a sign-out is done, to read again who is signed in. */
export interface ILoginFlowActions {
  login: LoginState;
  onLogin: (via: LoginVia) => Promise<string | null>;
  onSubmitCode: (code: string) => Promise<string | null>;
  onCancelLogin: () => Promise<void>;
  onLogout: () => Promise<string | null>;
}

export const useLoginFlow = (
  machine: MachineId,
  provider: Provider,
  account: string | undefined,
  onChanged: () => void,
): ILoginFlowActions => {
  const [login, setLogin] = useState<LoginState>(IDLE);
  const flowId = useRef<string | null>(null);
  /** The start is on its way: what the machine says of an earlier login meanwhile is not about this one. */
  const asking = useRef(false);
  const changed = useRef(onChanged);
  useEffect(() => {
    changed.current = onChanged;
  });
  const running = login.k === 'starting' || login.k === 'waiting' || login.k === 'checking';

  const take = useCallback(
    (status: LoginStatus) => {
      const { flow } = status;
      flowId.current = flow && !isFinished(flow) ? flow.id : null;
      setLogin(loginOf(flow));
      if (flow?.state !== 'done') return;
      // The voice runs on the machine's main sign-in of Codex: what waited for it goes on.
      if (provider === 'codex' && account === undefined) noteVoiceLogin(machine);
      changed.current();
    },
    [machine, provider, account],
  );

  /** Takes up the login that is on on the machine; false when none is. */
  const join = useCallback(async () => {
    const res = await loadLogin(machine, provider, account);
    if (!('ok' in res) || isFinished(res.value.flow)) return false;
    take(res.value);
    return true;
  }, [machine, provider, account, take]);

  useEffect(() => {
    let here = true;
    void loadLogin(machine, provider, account).then((res) => {
      if (here && !asking.current && 'ok' in res && !isFinished(res.value.flow)) take(res.value);
    });
    return () => {
      here = false;
    };
  }, [machine, provider, account, take]);

  useEffect(() => {
    if (!running) return;
    let live = true;
    const ask = () => {
      if (document.visibilityState === 'hidden') return;
      void loadLogin(machine, provider, account).then((res) => {
        if (!live || !('ok' in res)) return;
        if (asking.current && isFinished(res.value.flow)) return;
        // The machine knows of no login while one was on here: it started anew meanwhile, and the code is worth nothing.
        if (res.value.flow === null) setLogin({ k: 'failed', reason: t('next.login.interrupted') });
        else take(res.value);
      });
    };
    const timer = setInterval(ask, POLL_MS);
    // Back from the sign-in page: a phone holds the timers of a page behind another, so it is asked at once.
    document.addEventListener('visibilitychange', ask);
    window.addEventListener('pageshow', ask);
    return () => {
      live = false;
      clearInterval(timer);
      document.removeEventListener('visibilitychange', ask);
      window.removeEventListener('pageshow', ask);
    };
  }, [running, machine, provider, account, take]);

  const onLogin = useCallback(
    async (via: LoginVia) => {
      setLogin({ k: 'starting', installing: false });
      asking.current = true;
      const res = await startLogin(machine, provider, via, account);
      asking.current = false;
      if ('ok' in res) {
        take(res.value);
        return null;
      }
      // Started on another screen (`conflict`), or here with the answer lost on the way: that login is the one to go on
      // with, and starting another would only be refused.
      if ((res.r !== 'refused' || res.code === 'conflict') && (await join())) return null;
      setLogin(IDLE);
      return refusalText(res, t('next.login.startFailed'));
    },
    [machine, provider, account, take, join],
  );
  const onSubmitCode = useCallback(
    async (code: string) => {
      const id = flowId.current;
      if (id === null) return t('next.login.codeFailed');
      const res = await sendLoginCode(machine, provider, id, code, account);
      if (!('ok' in res)) return refusalText(res, t('next.login.codeFailed'));
      take(res.value);
      return null;
    },
    [machine, provider, account, take],
  );
  const onCancelLogin = useCallback(async () => {
    await cancelLogin(machine, provider, account);
    flowId.current = null;
    setLogin(IDLE);
  }, [machine, provider, account]);
  const onLogout = useCallback(async () => {
    const res = await logoutAgent(machine, provider, account);
    if (!('ok' in res))
      return res.r === 'refused' && res.code === 'forbidden'
        ? t('next.login.keyInEnv')
        : t('next.login.logoutFailed');
    setLogin(IDLE);
    onChanged();
    return null;
  }, [machine, provider, account, onChanged]);

  return { login, onLogin, onSubmitCode, onCancelLogin, onLogout };
};

/** What the card of one agent needs; `reload` re-reads the agent's settings once the sign-in changed. */
export const useAgentCredentials = (
  machine: MachineId,
  provider: Provider,
  settings: AgentSettings | null,
  reload: () => void,
): IAgentCredentials => {
  const seen = useMachineAccounts(machine, provider);
  const who = settings?.account.who ?? null;
  // The cluster keeps which account this machine was signed in with: the one the CLI holds now goes to it.
  useEffect(() => {
    void (who === null ? refreshAgentAccounts() : noteAgentAccount(machine, provider, who));
  }, [machine, provider, who]);
  const flow = useLoginFlow(machine, provider, undefined, reload);
  const onSaveKey = useCallback(
    async (value: string) => {
      const res = await putAgentKey(machine, provider, value);
      if (!('ok' in res)) return refusalText(res, t('next.providers.saveFailed'));
      reload();
      return null;
    },
    [machine, provider, reload],
  );

  return {
    ...flow,
    seen,
    // The machine does not give a key back, not even its digits: only that the agent signed in with one.
    key: { configured: settings?.account.signedIn === true && settings.account.method === 'key', tail: null },
    onSaveKey,
  };
};
