// The same way out of an unavailable call in a chat, the start field, quick settings and the day's digest.
import { VOICE_ROUTE, type IVoiceState } from '@/next/features/voice-live/api';
import type { TVoiceFail } from '@/next/features/voice-live/use-voice-call';
import { t } from '@/next/i18n';
import { goTo, ROUTE } from '@/next/routes/routes';

const voiceSettings = () => ({
  label: t('next.chatgpt.voice.settings'),
  onClick: () => goTo({ kind: ROUTE.settings, section: 'voice' }),
});

const signIn = () => ({
  label: t('next.chatgpt.voice.signIn'),
  onClick: () => goTo({ kind: ROUTE.settings, section: 'models', item: 'chatgpt' }),
});

/** When not ready, route is empty. Only the saved provider tells us which credential is missing. */
export const voiceSetup = (state: IVoiceState) => {
  if (state.provider === VOICE_ROUTE.gemini) {
    const hint = t('next.chatgpt.voice.geminiMissing');
    return { hint, text: hint, action: voiceSettings() };
  }
  if (state.provider === VOICE_ROUTE.key) {
    const hint = t('next.chatgpt.voice.openaiMissing');
    return {
      hint,
      text: hint,
      action: {
        label: t('next.chatgpt.voice.settings'),
        onClick: () => goTo({ kind: ROUTE.settings, section: 'models', item: 'media' }),
      },
    };
  }
  if (state.provider === VOICE_ROUTE.subscription || state.subscription)
    return {
      hint: t('next.chatgpt.voice.noLogin'),
      text: t('next.chatgpt.voice.fail.noLogin'),
      action: signIn(),
    };
  return {
    hint: t('next.chatgpt.voice.offHint'),
    text: t('next.chatgpt.voice.fail.off'),
    action: voiceSettings(),
  };
};

/** A credential or provider may also change between reading the state and opening the call. */
export const voiceFailureAction = (fail: TVoiceFail) => {
  if (fail === 'noLogin') return signIn();
  if (fail === 'off' || fail === 'geminiKey' || fail === 'geminiQuota' || fail === 'providerChanged')
    return voiceSettings();
  return undefined;
};
