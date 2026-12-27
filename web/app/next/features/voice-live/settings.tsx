// Settings → Voice input. The machine decides which voices are available for the selected provider.
import { useState } from 'react';
import {
  saveVoiceSettings,
  settingsOf,
  VOICE_TALK,
  type IVoiceSettings,
} from '@/next/features/voice-live/api';
import { Group, MenuRow, SwitchRow } from '@/next/features/settings/rows';
import MascotPick from '@/next/features/voice-live/mascot-pick';
import VoiceProviderSettings from '@/next/features/voice-live/settings-provider';
import { useVoiceState } from '@/next/features/voice-live/use-voice-state';
import WakeSettings from '@/next/features/voice-live/wake-settings';
import { t } from '@/next/i18n';
import VoiceSessionSettings from '@/next/features/voice-live/settings-session';
import type { MachineId } from '@/next/protocol/v2';
import { toast } from '@/next/ui/toast';

const voiceLabel = (v: string) => v.charAt(0).toUpperCase() + v.slice(1);

// Switching machines also discards any unfinished key entry and pending confirmations.
const VoiceLiveSettings = ({ machine }: { machine: MachineId }) => (
  <MachineVoiceSettings key={machine} machine={machine} />
);

const MachineVoiceSettings = ({ machine }: { machine: MachineId }) => {
  const [state] = useVoiceState(machine);
  const [busy, setBusy] = useState(false);

  if (!state) return null;
  const kept = settingsOf(state);
  const save = (change: Partial<IVoiceSettings>) => {
    if (busy) return;
    setBusy(true);
    void saveVoiceSettings(machine, { ...kept, ...change })
      .catch(() => toast(t('next.settings.failed'), { tone: 'error' }))
      .finally(() => setBusy(false));
  };

  return (
    <Group title={t('next.chatgpt.voice.group')}>
      <VoiceProviderSettings machine={machine} state={state} busy={busy} setBusy={setBusy} save={save} />
      {state.ready && (
        <MenuRow
          label={t('next.chatgpt.voice.voice')}
          value={state.voice}
          choices={state.voices.map((v) => ({ value: v, label: voiceLabel(v), sub: null }))}
          busy={busy}
          onPick={(v) => save({ voice: String(v) })}
        />
      )}
      {state.ready && (
        <MenuRow
          label={t('next.chatgpt.voice.talk')}
          value={state.talk}
          choices={[
            {
              value: VOICE_TALK.text,
              label: t('next.chatgpt.voice.talkText'),
              sub: t('next.chatgpt.voice.talkTextSub'),
            },
            {
              value: VOICE_TALK.voice,
              label: t('next.chatgpt.voice.talkVoice'),
              sub: t('next.chatgpt.voice.talkVoiceSub'),
            },
          ]}
          busy={busy}
          onPick={(v) => save({ talk: v === VOICE_TALK.voice ? VOICE_TALK.voice : VOICE_TALK.text })}
        />
      )}
      {state.ready && <MascotPick />}
      {state.ready && (
        <SwitchRow
          label={t('next.chatgpt.voice.barge')}
          hint={t('next.chatgpt.voice.bargeHint')}
          on={state.barge}
          busy={busy}
          onChange={(on) => save({ noBarge: !on })}
        />
      )}
      {state.ready && <VoiceSessionSettings state={state} busy={busy} save={save} />}
      {state.ready && <WakeSettings machine={machine} />}
    </Group>
  );
};

export default VoiceLiveSettings;
