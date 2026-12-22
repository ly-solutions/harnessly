// The recognition models a person may pick for dictation, as the «Голосовой ввод» menu lists them. A cloud model without
// its key on the machine is shown but cannot be picked; its line says where the key goes. The ChatGPT plan's model needs
// no key but the machine's Codex signed in by a plan: without it the model can be picked, for the pick leads to the
// sign-in. Its line says when the recording leaves the machine, which depends
// on the person's yes to words while they speak.
import type { ChatGPTAccount, SpeechKeys } from '@/next/features/providers/speech-keys';
import type { IChoice } from '@/next/features/settings/options';
import { t } from '@/next/i18n';
import { VOICE_ENGINE_IDS, withVoiceEngine, type VoiceEngineId, type VoiceSettings } from '@/next/stores/me';

/** `person@example.org · Plus`; '' when the sign-in does not say whose it is. */
export const accountText = (account: ChatGPTAccount | null | undefined): string => {
  const plan = account?.plan ?? '';
  return [account?.email ?? '', plan && plan[0].toUpperCase() + plan.slice(1)].filter(Boolean).join(' · ');
};

const isReady = (engine: VoiceEngineId, keys: SpeechKeys | null): boolean => {
  if (engine === 'local') return true;
  if (keys === null) return false;
  if (engine === 'chatgpt') return keys.chatgpt === true;
  return keys[engine].configured;
};

const subOf = (engine: VoiceEngineId, voice: VoiceSettings): string =>
  engine === 'chatgpt' && !withVoiceEngine(voice, engine).live
    ? t('next.settings.voice.recognizer.chatgpt.subWhole')
    : t(`next.settings.voice.recognizer.${engine}.sub`);

/** The line under a model; before the machine has said what it has, the ChatGPT plan's says only what it is. */
const lineOf = (engine: VoiceEngineId, keys: SpeechKeys | null, voice: VoiceSettings): string => {
  if (isReady(engine, keys) || (engine === 'chatgpt' && keys === null)) return subOf(engine, voice);
  return t(
    engine === 'chatgpt'
      ? 'next.settings.voice.recognizer.chatgpt.noLogin'
      : 'next.settings.voice.recognizer.noKey',
  );
};

export const engineChoices = (keys: SpeechKeys | null, voice: VoiceSettings): IChoice[] =>
  VOICE_ENGINE_IDS.map((engine) => ({
    value: engine,
    label: t(`next.settings.voice.recognizer.${engine}`),
    sub: lineOf(engine, keys, voice),
    disabled: engine === 'chatgpt' ? keys === null : !isReady(engine, keys),
  }));
