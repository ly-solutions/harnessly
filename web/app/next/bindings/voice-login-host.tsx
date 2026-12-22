// The one sheet of the voice's sign-in (stores/voice-login.ts), over whatever the person has open. The sign-in belongs to
// the machine and goes on when the sheet is closed: the host keeps looking after it and says when it is done.
import { useCallback, useEffect, useRef, useState } from 'react';
import { useLoginFlow } from '@/next/bindings/settings-credentials';
import {
  knowVoiceLogin,
  useVoiceLoginWatch,
  WATCH_SHEET_MS,
} from '@/next/features/accounts/voice-login-watch';
import VoiceLogin, { type IVoiceAccount } from '@/next/features/accounts/voice-login';
import { loadState } from '@/next/features/chatgpt/api';
import { loadSpeechKeys } from '@/next/features/providers/speech-keys';
import { t } from '@/next/i18n';
import { noteAgentAccount, useMachineAccounts } from '@/next/stores/agent-accounts';
import { useMachine } from '@/next/stores/machines';
import { closeVoiceLogin, useVoiceLoginAsk, type IVoiceLoginAsk } from '@/next/stores/voice-login';
import { toast } from '@/next/ui/toast';

const NOBODY: IVoiceAccount = { email: '', plan: '' };

/** The account of the plain ChatGPT chat, which is another sign-in; null without one or on a machine without the chat. */
const usePlainAccount = (machine: string): string | null => {
  const [plain, setPlain] = useState<string | null>(null);
  useEffect(() => {
    let live = true;
    loadState(machine).then(
      (state) => {
        const signedIn = state.accounts?.filter((a) => a.signedIn) ?? [];
        if (live) setPlain((signedIn.find((a) => a.active) ?? signedIn[0])?.label ?? null);
      },
      () => {},
    );
    return () => {
      live = false;
    };
  }, [machine]);
  return plain;
};

const Host = ({ ask, open }: { ask: IVoiceLoginAsk; open: boolean }) => {
  const { machine, why } = ask;
  const [done, setDone] = useState<IVoiceAccount | null>(null);
  const view = useMachine(machine);
  const plain = usePlainAccount(machine);
  const seen = useMachineAccounts(machine, 'codex');
  const isOpen = useRef(open);
  useEffect(() => {
    isOpen.current = open;
  });
  const onDone = useCallback(() => {
    setDone(NOBODY);
    // The sheet was closed before the sign-in was through: the person is told where they are now.
    if (!isOpen.current) toast(t('next.voice.login.later'), { tone: 'success' });
    void loadSpeechKeys(machine).then((res) => {
      if (!('ok' in res)) return;
      knowVoiceLogin(machine, res.value);
      if (!res.value.chatgptAccount) return;
      const account = res.value.chatgptAccount;
      setDone(account);
      if (account.email) void noteAgentAccount(machine, 'codex', account.email);
    });
  }, [machine]);
  const flow = useLoginFlow(machine, 'codex', undefined, onDone);
  // Signed in on another device, before the sheet was opened or while it is: there is nothing left to do here. A
  // sign-in that is on in this sheet is followed by the flow itself.
  const resting = flow.login.k === 'idle' || flow.login.k === 'failed';
  useVoiceLoginWatch(machine, open && !done && resting ? why : null, WATCH_SHEET_MS, onDone);
  return (
    <VoiceLogin
      open={open}
      onClose={closeVoiceLogin}
      machine={view?.machine.name ?? machine}
      why={why}
      plain={plain}
      login={flow.login}
      actions={flow}
      seen={seen}
      done={done}
      onAnother={() => setDone(null)}
    />
  );
};

const VoiceLoginHost = () => {
  const ask = useVoiceLoginAsk();
  // The last ask stays after the sheet closed, for its way out and for a sign-in that goes on; `turn` starts a new one
  // anew, so what the last one ended with is not shown again.
  const [kept, setKept] = useState<{ ask: IVoiceLoginAsk; turn: number } | null>(null);
  if (ask && kept?.ask !== ask) setKept({ ask, turn: (kept?.turn ?? 0) + 1 });
  return kept && <Host key={kept.turn} ask={kept.ask} open={ask !== null} />;
};

export default VoiceLoginHost;
