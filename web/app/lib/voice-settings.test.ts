// The voiceAssistant switch of the voice settings: on by default, only a boolean is taken, a patch merges.
import { describe, expect, it } from 'vitest';
import { DEFAULT_VOICE_SETTINGS, isValidVoiceSettingsPatch, mergeVoiceSettings } from '@/lib/voice-settings';

describe('voiceAssistant', () => {
  it('is on by default', () => {
    expect(DEFAULT_VOICE_SETTINGS.voiceAssistant).toBe(true);
    expect(mergeVoiceSettings(DEFAULT_VOICE_SETTINGS, { lang: 'en' }).voiceAssistant).toBe(true);
  });

  it('takes only a boolean, and merges', () => {
    expect(isValidVoiceSettingsPatch({ voiceAssistant: false })).toBe(true);
    expect(isValidVoiceSettingsPatch({ voiceAssistant: 'off' })).toBe(false);
    expect(isValidVoiceSettingsPatch({ voiceAssistant: null })).toBe(false);
    expect(mergeVoiceSettings(DEFAULT_VOICE_SETTINGS, { voiceAssistant: false }).voiceAssistant).toBe(false);
  });
});
