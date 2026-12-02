// The voice-assistant switch (docs/voice-assistant.md «Migration»): voiceSettings.voiceAssistant of the
// machine's settings file (/api/config). On (the default), an agent chat's voice button starts the assistant's talk
// with that chat in focus; off, the voice talks inside the chat as before. One value per machine, shared by the
// settings page and every chat's button.
import { useEffect, useSyncExternalStore } from 'react';
import { getPage, sendJson } from '@/next/core/net/http';
import { runtimePath } from '@/next/core/net/machine';
import type { MachineId } from '@/next/protocol/v2';

const TIMEOUT_MS = 15_000;

/** What an unset or broken value means: the assistant is on. */
export const VOICE_ASSISTANT_DEFAULT = true;

const isObj = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null;

/** The switch from the settings file: anything but a boolean counts as the default. */
export const readVoiceAssistant = (config: unknown): boolean => {
  const voice = isObj(config) ? config.voiceSettings : null;
  const on = isObj(voice) ? voice.voiceAssistant : undefined;
  return typeof on === 'boolean' ? on : VOICE_ASSISTANT_DEFAULT;
};

const values = new Map<MachineId, boolean>();
const listeners = new Set<() => void>();
const loading = new Set<MachineId>();

const notify = () => {
  for (const l of [...listeners]) l();
};

const configPath = (machine: MachineId) => runtimePath('/api/config', machine);

const fetchValue = async (machine: MachineId) => {
  if (loading.has(machine)) return;
  loading.add(machine);
  const res = await getPage(configPath(machine), readVoiceAssistant, TIMEOUT_MS);
  loading.delete(machine);
  if ('ok' in res) {
    values.set(machine, res.value);
    notify();
  }
};

const subscribe = (l: () => void) => {
  listeners.add(l);
  return () => listeners.delete(l);
};

/** The machine's switch: the default until read (a chat's button must not wait for it). */
export const useVoiceAssistant = (machine: MachineId): boolean => {
  const on = useSyncExternalStore(
    subscribe,
    () => values.get(machine) ?? null,
    () => null,
  );
  useEffect(() => {
    if (!values.has(machine)) void fetchValue(machine);
  }, [machine]);
  return on ?? VOICE_ASSISTANT_DEFAULT;
};

/** Turns the assistant on or off in the machine's settings; false when the machine refused it. */
export const setVoiceAssistant = async (machine: MachineId, on: boolean): Promise<boolean> => {
  const res = await sendJson(
    configPath(machine),
    { voiceSettings: { voiceAssistant: on } },
    () => null,
    TIMEOUT_MS,
  );
  if (!('ok' in res)) return false;
  values.set(machine, on);
  notify();
  return true;
};

/** For tests: forget what was read, or set a machine's value. */
export const resetVoiceAssistant = (machine?: MachineId, on?: boolean) => {
  values.clear();
  loading.clear();
  if (machine !== undefined && on !== undefined) values.set(machine, on);
  notify();
};
