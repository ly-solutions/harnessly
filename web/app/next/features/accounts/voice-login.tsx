// The sign-in the voice asks for, in one box: dictation by the ChatGPT plan and the voice talk run on the machine's
// sign-in of Codex, which a person who has only the plain ChatGPT chat has never made. It says which sign-in it is and
// why another one does not do, and then holds the same panel as Settings.
import LoginPanel from '@/next/features/accounts/login-panel';
import type { ICredentialActions, LoginState } from '@/next/features/accounts/model';
import SeenAccounts from '@/next/features/accounts/seen-accounts';
import { t } from '@/next/i18n';
import type { AgentAccount } from '@/next/protocol/v2';
import type { VoiceLoginWhy } from '@/next/stores/voice-login';
import Icon from '@/next/ui/icon';
import Modal from '@/next/features/shell/modal';
import '@/next/styles/providers.css';

/** The panel always offers a fresh sign-in: the machine may still count a refused one as signed in. */
const SIGNED_OUT: AgentAccount = { signedIn: false, method: null, plan: null, who: null };

/** Whose sign-in the voice got: the address and the plan, '' for what the machine does not know. */
export interface IVoiceAccount {
  email: string;
  plan: string;
}

export interface IVoiceLoginProps {
  open: boolean;
  onClose: () => void;
  machine: string;
  why: VoiceLoginWhy;
  /** The account of the plain ChatGPT chat on this machine; null when it has none. */
  plain: string | null;
  login: LoginState;
  actions: Pick<ICredentialActions, 'onLogin' | 'onSubmitCode' | 'onCancelLogin'>;
  /** The accounts this machine was signed in with; undefined while not read. */
  seen: readonly string[] | undefined;
  /** The sign-in went through; null before it. */
  done: IVoiceAccount | null;
  /** From the done state back to a sign-in. */
  onAnother: () => void;
}

const VoiceLogin = ({
  open,
  onClose,
  machine,
  why,
  plain,
  login,
  actions,
  seen,
  done,
  onAnother,
}: IVoiceLoginProps) => {
  const free = done?.plan === 'free';
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t('next.voice.login.title')}
      lead={done ? undefined : t(`next.voice.login.lead.${why}`, { machine })}
      boxClass="hx-voicelogin"
    >
      <div className="hx-modal__body">
        {done ? (
          <div className="hx-voicelogin__done" role="status">
            <Icon name={free ? 'triangle-alert' : 'circle-check'} className={free ? 'is-warn' : 'is-ok'} />
            <span>
              <strong>
                {done.email
                  ? t('next.voice.login.done', { who: done.email })
                  : t('next.voice.login.doneNobody')}
              </strong>
              <span>{t(free ? 'next.voice.login.noPlan' : 'next.voice.login.doneNote')}</span>
            </span>
          </div>
        ) : (
          <>
            {plain !== null && (
              <p className="hx-voicelogin__plain">{t('next.voice.login.plain', { who: plain })}</p>
            )}
            <SeenAccounts seen={seen} />
            <LoginPanel
              via="subscription"
              account={SIGNED_OUT}
              login={login}
              onLogin={actions.onLogin}
              onSubmitCode={actions.onSubmitCode}
              onCancel={actions.onCancelLogin}
              onLogout={() => Promise.resolve(null)}
            />
          </>
        )}
      </div>
      {done && (
        <div className="hx-modal__foot">
          {free && (
            <button type="button" className="hx-btn" data-variant="ghost" onClick={onAnother}>
              {t('next.voice.login.another')}
            </button>
          )}
          <button type="button" className="hx-btn" data-variant="primary" onClick={onClose}>
            {t('next.voice.login.close')}
          </button>
        </div>
      )}
    </Modal>
  );
};

export default VoiceLogin;
