// The same way out of an unavailable call in a chat, the start field, quick settings and the day's digest.
import { VOICE_ROUTE, type IVoiceState } from '@/next/features/voice-live/api';
import type { TVoiceFail } from '@/next/features/voice-live/use-voice-call';
import { t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';
import { machinesStore } from '@/next/stores/machines';
import { goTo, ROUTE } from '@/next/routes/routes';

const voiceSettings = () => ({
  label: t('next.chatgpt.voice.settings'),
  onClick: () => goTo({ kind: ROUTE.settings, section: 'voice' }),
});

// The subscription route uses Codex on the machine taking the call. The
// standalone ChatGPT accounts page can already have an active account.
const codexSettings = (machine: MachineId | null) =>
  machine
    ? {
        label: t('next.chatgpt.voice.signIn'),
        onClick: () => goTo({ kind: ROUTE.settings, section: 'codex', item: machine }),
      }
    : voiceSettings();

/** When not ready, route is empty. Only the saved provider tells us which credential is missing. */
export const voiceSetup = (state: IVoiceState, machine: MachineId | null) => {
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
  if (state.provider === VOICE_ROUTE.subscription || state.subscription) {
    if (state.signedIn) {
      const hint = t('next.chatgpt.voice.subscriptionUnavailable');
      return { hint, text: hint, action: voiceSettings() };
    }
    const name = machine ? machinesStore.get(machine)?.machine.name : null;
    return {
      hint: t('next.chatgpt.voice.noLogin'),
      text: name
        ? t('next.chatgpt.voice.machineNoLogin', { machine: name })
        : t('next.chatgpt.voice.fail.noLogin'),
      action: codexSettings(machine),
    };
  }
  return {
    hint: t('next.chatgpt.voice.offHint'),
    text: t('next.chatgpt.voice.fail.off'),
    action: voiceSettings(),
  };
};

/** A credential or provider may also change between reading the state and opening the call. */
export const voiceFailureAction = (fail: TVoiceFail, machine: MachineId) => {
  if (fail === 'noLogin') return codexSettings(machine);
  if (fail === 'off' || fail === 'geminiKey' || fail === 'geminiQuota' || fail === 'providerChanged')
    return voiceSettings();
  return undefined;
};
