// The login card of a chat whose last turn failed because the agent's sign-in ran out: the login runs on the chat's
// machine for the chat's agent; once it went through, the card sends the turn's message again.
import { HOOK_FAILED } from '@/next/features/chat/hook-notice';
import { t } from '@/next/i18n';
import { LOGIN_COMMANDS } from '@/next/features/composer/agents';
import { useCallback, useEffect, useState } from 'react';
import { useAgentCredentials } from '@/next/bindings/settings-credentials';
import CopyButton from '@/next/features/chat/copy-button';
import LoginCard, { isLoginLost } from '@/next/features/chat/login-card';
import type { FeedItem, TurnItem } from '@/next/features/chat/types';
import { loadAgentSettings } from '@/next/features/settings/api';
import type { AgentSettings, MachineId, Provider } from '@/next/protocol/v2';
import { Button } from '@/next/ui/button';
import Icon from '@/next/ui/icon';

/** The last turn of the feed when it ended on a lost sign-in; null otherwise (a newer message hides the card). */
export const loginLostTurn = (items: readonly FeedItem[] | null): TurnItem | null => {
  const last = items?.at(-1);
  if (last?.kind !== 'turn' || last.turn.status === 'live') return null;
  if (isLoginLost(last.turn.failure?.detail)) return last;
  // The agent's own error notice as the turn's last step: «Login expired · Please run /login».
  const end = last.steps?.filter((step) => !(step.t === 'notice' && step.code === HOOK_FAILED)).at(-1);
  return end?.t === 'notice' && end.level === 'error' && isLoginLost(end.detail) ? last : null;
};

interface IChatLoginProps {
  machine: MachineId;
  provider: Provider;
  onRetry: (() => Promise<void>) | null;
}

/** Keyed by the failed turn: a later failure starts a card of its own. The accounts this machine was signed in with
 *  come from the cluster; the agent's settings are read when the card opens and again once the login went through,
 *  so the account it signed in with reaches the cluster too. */
const ManagedChatLogin = ({ machine, provider, onRetry }: IChatLoginProps) => {
  const [done, setDone] = useState(false);
  const [settings, setSettings] = useState<AgentSettings | null>(null);
  const onDone = useCallback(() => setDone(true), []);
  const credentials = useAgentCredentials(machine, provider, settings, onDone);
  useEffect(() => {
    let live = true;
    void loadAgentSettings(machine, provider).then((res) => {
      if (live && 'ok' in res) setSettings(res.value);
    });
    return () => {
      live = false;
    };
  }, [machine, provider, done]);
  return (
    <LoginCard
      provider={provider}
      login={credentials.login}
      actions={credentials}
      done={done}
      seen={credentials.seen}
      onRetry={onRetry}
    />
  );
};

/** Antigravity signs in only by its own command on the machine: the card gives it to copy, in the frame of the others. */
const CommandChatLogin = ({ onRetry }: IChatLoginProps) => (
  <div className="hx-terminalfailure" data-acts="below" role="alert">
    <Icon name="log-in" size="sm" className="hx-terminalfailure__ic" />
    <span className="hx-terminalfailure__body">
      <strong className="hx-terminalfailure__title">
        {t('next.loginCard.title', { agent: t('next.settings.accounts.name.antigravity') })}
      </strong>
      <span className="hx-terminalfailure__text">
        {t('next.picker.loginRequired', {
          agent: t('next.settings.accounts.name.antigravity'),
          command: LOGIN_COMMANDS.antigravity,
        })}
      </span>
    </span>
    <CopyButton text={LOGIN_COMMANDS.antigravity} />
    {onRetry && (
      <Button size="sm" variant="primary" onClick={() => void onRetry()}>
        {t('next.loginCard.retry')}
      </Button>
    )}
  </div>
);

const ChatLogin = (props: IChatLoginProps) =>
  props.provider === 'antigravity' ? <CommandChatLogin {...props} /> : <ManagedChatLogin {...props} />;

export default ChatLogin;
