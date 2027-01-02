import type { MachineId } from '@/next/protocol/v2';
import type { IAssistantClip } from '@/next/features/voice-live/assistant-call';
import { voiceNow } from '@/next/features/voice-live/field';

type Grant = { id: string; generation: number; chat: string | null; machine: string | null };
type Call = (op: string, args: Record<string, unknown>) => Promise<unknown>;

export function commandGrant(raw: unknown): Grant | null {
  if (!raw || typeof raw !== 'object') return null;
  const { id, generation, chat, machine } = raw as Grant;
  if (
    typeof id !== 'string' ||
    !/^[a-f0-9-]{36}$/i.test(id) ||
    !Number.isSafeInteger(generation) ||
    !(chat === null || typeof chat === 'string') ||
    !(machine === null || typeof machine === 'string')
  )
    return null;
  return { id, generation, chat, machine };
}

// Only Desktop owns the switch. Audio is transcribed on the chosen machine,
// while each resulting command still passes through Desktop's input checks.
export function runCommandSession(
  grant: Grant,
  machine: MachineId | null,
  call: Call,
  first?: IAssistantClip,
) {
  let alive = true,
    sequence = 0;
  let cancel: (() => void) | undefined;
  const current = () => alive && !voiceNow();
  const end = (reason: string) => {
    if (!alive) return;
    alive = false;
    cancel?.();
    first?.cancel();
    void call('control.spoken', { ...grant, stage: 'end', reason }).catch(() => undefined);
  };
  const emit = async (stage: string, text?: string) => {
    if (!current()) return end('stop');
    try {
      const accepted = await call('control.spoken', {
        ...grant,
        stage,
        ...(text ? { sequence: ++sequence, text } : {}),
      });
      if (accepted !== true && stage !== 'stop') end('error');
    } catch {
      if (stage !== 'stop') end('error');
    }
  };
  const open = async () => {
    if (!machine || !current()) return end('error');
    const { startCommands } = await import('./continuous-commands');
    if (!current()) return end('stop');
    let audio: Blob | undefined;
    if (first) {
      const { wavBlob } = await import('./continuous-mic');
      const samples = await first.take();
      if (!samples || !current() || first.signal.aborted) {
        samples?.fill(0);
        return end('stop');
      }
      try {
        audio = wavBlob(samples, first.sampleRate);
      } finally {
        samples.fill(0);
      }
    }
    cancel = startCommands({
      machine,
      current,
      first: audio,
      onState: (phase) => void emit(phase),
      onStop: end,
      onStopWord: () => emit('stop'),
      execute: (text) => emit('command', text),
    });
  };
  void open().catch(() => end('error'));
  return () => end('stop');
}
