// The recognition models a person may pick for dictation, as the «Голосовой ввод» menu lists them. A cloud model without
// its key on the machine is shown but cannot be picked; its line says where the key goes. The ChatGPT plan's model needs
// no key but the machine's Codex signed in by a plan; its line says when the recording leaves the machine, which depends
// on the person's yes to words while they speak.
import type { SpeechKeys } from '@/next/features/providers/speech-keys';
import type { IChoice } from '@/next/features/settings/options';
import { t } from '@/next/i18n';
import { VOICE_ENGINE_IDS, withVoiceEngine, type VoiceEngineId, type VoiceSettings } from '@/next/stores/me';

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

export const engineChoices = (keys: SpeechKeys | null, voice: VoiceSettings): IChoice[] =>
  VOICE_ENGINE_IDS.map((engine) => {
    const ready = isReady(engine, keys);
    return {
      value: engine,
      label: t(`next.settings.voice.recognizer.${engine}`),
      sub: ready
        ? subOf(engine, voice)
        : engine === 'chatgpt'
          ? t('next.settings.voice.recognizer.chatgpt.noLogin')
          : t('next.settings.voice.recognizer.noKey'),
      disabled: !ready,
    };
  });
