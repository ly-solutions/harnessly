import { useEffect, useState } from 'react';
import KeyPanel from '@/next/features/providers/key-panel';
import { deleteSpeechKey, loadSpeechKeys, putSpeechKey } from '@/next/features/providers/speech-keys';
import { LinkRow, MenuRow, Note, SwitchRow } from '@/next/features/settings/rows';
import {
  refreshVoiceState,
  VOICE_ROUTE,
  type IVoiceSettings,
  type IVoiceState,
} from '@/next/features/voice-live/api';
import { voiceSetup } from '@/next/features/voice-live/voice-setup';
import { t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';

interface IProps {
  machine: MachineId;
  state: IVoiceState;
  busy: boolean;
  setBusy: (busy: boolean) => void;
  save: (change: Partial<IVoiceSettings>) => void;
}

const GeminiKey = ({ machine, state, busy, setBusy }: Omit<IProps, 'save'>) => {
  const configured = !!state.hasGeminiKey;
  const [tail, setTail] = useState<string | null>(null);
  // A saved key is never read back. The list offers just its masked suffix.
  useEffect(() => {
    if (busy || !configured || tail) return;
    let live = true;
    void loadSpeechKeys(machine).then((res) => {
      if (live && 'ok' in res) setTail(res.value.gemini?.tail ?? null);
    });
    return () => {
      live = false;
    };
  }, [machine, configured, tail, busy]);

  const edit = async (key: string | null) => {
    const failed = t(key === null ? 'next.providers.removeFailed' : 'next.providers.saveFailed');
    setBusy(true);
    try {
      const res =
        key === null ? await deleteSpeechKey(machine, 'gemini') : await putSpeechKey(machine, 'gemini', key);
      if (!('ok' in res) || res.value.gemini?.configured !== (key !== null)) return failed;
      setTail(res.value.gemini?.tail ?? null);
      const refreshed = await refreshVoiceState(machine).catch(() => null);
      return refreshed ? null : t('next.chatgpt.voice.refreshFailed');
    } catch {
      return failed;
    } finally {
      setBusy(false);
    }
  };
  const label = t('next.chatgpt.voice.providerGemini');
  return (
    <div className="hx-vstyle__about" aria-busy={busy || undefined}>
      <a
        className="hx-preset__link"
        href="https://aistudio.google.com/apikey"
        target="_blank"
        rel="noopener noreferrer"
      >
        {t('next.chatgpt.voice.geminiGetKey')}
      </a>
      <div inert={busy || undefined}>
        <KeyPanel
          hint={configured ? t('next.chatgpt.voice.geminiSaved', { tail: tail ?? '' }).trim() : label}
          label={label}
          saved={{ configured, tail }}
          onSave={edit}
          onRemove={() => edit(null)}
        />
      </div>
    </div>
  );
};

const VoiceProviderSettings = ({ machine, state, busy, setBusy, save }: IProps) => {
  if (state.hasGeminiKey === undefined)
    return (
      <>
        <SwitchRow
          label={t('next.chatgpt.voice.switch')}
          hint={t('next.chatgpt.voice.risk')}
          on={state.subscription}
          busy={busy}
          onChange={(subscription) => save({ subscription })}
        />
        {state.route === VOICE_ROUTE.key && <Note>{t('next.chatgpt.voice.byKey')}</Note>}
        {state.subscription && !state.signedIn && !state.hasKey && (
          <Note>{t('next.chatgpt.voice.noLogin')}</Note>
        )}
      </>
    );

  const choices = [
    {
      value: VOICE_ROUTE.subscription,
      label: t('next.chatgpt.voice.providerSubscription'),
      sub: t('next.chatgpt.voice.risk'),
    },
    {
      value: VOICE_ROUTE.gemini,
      label: t('next.chatgpt.voice.providerGemini'),
      sub: t('next.chatgpt.voice.geminiNotice'),
    },
    {
      value: VOICE_ROUTE.key,
      label: t('next.chatgpt.voice.providerOpenai'),
      sub: t('next.chatgpt.voice.byKey'),
    },
  ];
  // A fallback is a placeholder, so picking the same route can pin it explicitly.
  const active = state.provider || state.route || (state.subscription ? VOICE_ROUTE.subscription : null);
  const current = choices.find((choice) => choice.value === active);
  const setup = !state.ready && active && active !== VOICE_ROUTE.gemini ? voiceSetup(state, machine) : null;
  return (
    <>
      <MenuRow
        label={t('next.chatgpt.voice.provider')}
        value={state.provider || null}
        placeholder={current && t('next.chatgpt.voice.providerAuto', { provider: current.label })}
        hint={current?.sub}
        choices={choices}
        busy={busy}
        onPick={(value) => {
          const provider = choices.find((choice) => choice.value === value)?.value;
          if (provider) save({ provider, subscription: provider === VOICE_ROUTE.subscription });
        }}
      />
      {active === VOICE_ROUTE.gemini && (
        <GeminiKey machine={machine} state={state} busy={busy} setBusy={setBusy} />
      )}
      {setup && <LinkRow label={setup.hint} action={setup.action.label} onAction={setup.action.onClick} />}
      {!state.provider && state.subscription && state.route === VOICE_ROUTE.key && (
        <Note>{t('next.chatgpt.voice.risk')}</Note>
      )}
    </>
  );
};

export default VoiceProviderSettings;
