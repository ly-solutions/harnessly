// The other sign-ins of the Codex CLI on the Codex page of Settings: the list as the machine keeps it, and for each the
// login that runs in its own home. A change goes to the machine first; the list shown is the one it answers with.
import { useCallback, useEffect, useState } from 'react';
import { refusalOf } from '@/next/bindings/settings-changes';
import { AccountLimits } from '@/next/bindings/account-limits';
import { refreshLimits, useKnownLimits, type TKnownLimits } from '@/next/bindings/use-limits';
import { useLoginFlow } from '@/next/bindings/settings-credentials';
import LoginPanel from '@/next/features/accounts/login-panel';
import {
  addCodexLogin,
  loadCodexLogins,
  removeCodexLogin,
  renameCodexLogin,
  setCodexLoginMain,
  type ICodexLogin,
  type ICodexLogins,
} from '@/next/features/settings/codex-logins-api';
import CodexLoginsGroup, { CodexLoginCard } from '@/next/features/settings/codex-logins-group';
import { SetButton } from '@/next/features/settings/rows';
import { useMachine } from '@/next/stores/machines';
import { goTo, HOME } from '@/next/routes/routes';
import {
  newChatChoiceStore,
  newChatMachineStore,
  newChatProjectStore,
  resetHome,
} from '@/next/stores/new-chat';
import { firstChoice, pickerAgents, withModel, type IPickerAgent } from '@/next/features/composer/agents';
import { readLastChoice } from '@/next/features/composer/start-choice';
import { profileLimitsOf } from '@/next/features/limits/model';
import { isRefused, type TAnswerOutcome } from '@/next/features/settings/platform-answer';
import { t } from '@/next/i18n';
import type { AgentAccount, MachineId } from '@/next/protocol/v2';
import { noteCodexMain } from '@/next/stores/codex-main';

export const CodexAccountUsage = ({
  machine,
  profile,
  known,
}: {
  machine: MachineId;
  profile?: string;
  known: TKnownLimits;
}) => {
  const view = useMachine(machine);
  const routes = pickerAgents(view?.machine.agents ?? []).filter(
    (a) =>
      a.available &&
      a.models.length &&
      ((a.provider === 'codex' && (a.profile ?? null) === (profile ?? null)) ||
        (a.provider === 'claude' && a.profile === (profile ? 'gpt-' + profile : 'gpt'))),
  );
  const start = (a: IPickerAgent) => {
    const last = readLastChoice();
    const model = a.models.find((m) => m.id === last?.model);
    const choice = last && model ? withModel(last, a, model) : firstChoice(a);
    newChatProjectStore.set(null);
    newChatMachineStore.set(machine);
    resetHome();
    newChatChoiceStore.set({ machine, choice });
    goTo(HOME);
  };
  const own = known ? (profile ? profileLimitsOf(known, profile) : known.codex) : null;
  return (
    <AccountLimits machine={machine} account={profile ?? 'codex'} limits={own} loading={known === undefined}>
      {routes.map((a) => (
        <SetButton key={a.provider} tone="ghost" onClick={() => start(a)}>
          {t('next.limits.startWith', { cli: a.provider === 'codex' ? 'Codex CLI' : 'Claude Code' })}
        </SetButton>
      ))}
    </AccountLimits>
  );
};

const accountOf = (login: ICodexLogin): AgentAccount =>
  login.account === ''
    ? { signedIn: false, method: null, plan: null, who: null }
    : { signedIn: true, method: 'subscription', plan: null, who: login.account };

interface ICodexLoginRowProps {
  machine: MachineId;
  login: ICodexLogin;
  known: TKnownLimits;
  reload: () => Promise<void>;
}

const CodexLoginRow = ({ machine, login, known, reload }: ICodexLoginRowProps) => {
  const { profile } = login;
  // The machine asks for a new sign-in's limits by itself; the page takes them as they come.
  const onChanged = useCallback(
    () => void reload().then(() => refreshLimits(machine, [profile]).catch(() => undefined)),
    [reload, machine, profile],
  );
  const flow = useLoginFlow(machine, 'codex', login.id, onChanged);
  const change = async <T,>(res: Promise<TAnswerOutcome<T>>) => {
    const got = await res;
    const refused = refusalOf(got);
    if (refused !== null) return refused;
    if (!('ok' in got) || isRefused(got.value)) return t('next.settings.failed');
    await reload();
    return null;
  };
  return (
    <CodexLoginCard
      login={login}
      onRename={(name) => change(renameCodexLogin(machine, login.id, name))}
      onRemove={() => change(removeCodexLogin(machine, login.id))}
      onMain={(main) => change(setCodexLoginMain(machine, login.id, main))}
      onLogout={flow.onLogout}
      left={
        login.account !== '' ? (
          <CodexAccountUsage machine={machine} profile={profile} known={known} />
        ) : undefined
      }
    >
      <LoginPanel
        via="subscription"
        account={accountOf(login)}
        login={flow.login}
        onLogin={flow.onLogin}
        onSubmitCode={flow.onSubmitCode}
        onCancel={flow.onCancelLogin}
        onLogout={flow.onLogout}
      />
    </CodexLoginCard>
  );
};

export const CodexLogins = ({ machine }: { machine: MachineId }) => {
  const known = useKnownLimits(machine);
  // null: not read yet (or the machine has no such list: an older runtime). Nothing is drawn until it is read.
  const [box, setBox] = useState<{ machine: MachineId; got: ICodexLogins } | null>(null);

  const reload = useCallback(async () => {
    const res = await loadCodexLogins(machine);
    if ('ok' in res && !isRefused(res.value)) {
      setBox({ machine, got: res.value });
      noteCodexMain(machine, res.value.logins.find((l) => l.main)?.profile ?? null);
    }
  }, [machine]);

  useEffect(() => {
    let live = true;
    void loadCodexLogins(machine).then((res) => {
      if (live && 'ok' in res && !isRefused(res.value)) {
        setBox({ machine, got: res.value });
        noteCodexMain(machine, res.value.logins.find((l) => l.main)?.profile ?? null);
      }
    });
    return () => {
      live = false;
    };
  }, [machine]);

  const got = box !== null && box.machine === machine ? box.got : null;
  return (
    <CodexLoginsGroup
      logins={got === null ? null : got.logins}
      full={got !== null && got.logins.length >= got.max}
      onAdd={async (name) => {
        const res = await addCodexLogin(machine, name);
        const refused = refusalOf(res);
        if (refused !== null) return refused;
        if (!('ok' in res) || isRefused(res.value)) return t('next.settings.failed');
        await reload();
        return null;
      }}
      renderLogin={(login) => (
        <CodexLoginRow key={login.id} machine={machine} login={login} known={known} reload={reload} />
      )}
    />
  );
};
