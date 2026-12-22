// The keys of the cloud recognition models (the runtime's <platform>/voice/keys), kept beside the vendors' keys: OpenAI's
// key, Yandex Cloud's API key and, if the account needs it, the folder's id. As everywhere, a key goes out in the body
// of the PUT and is never read back: the answers carry only «configured» and the last characters.
import { getPage, sendBody, sendPage } from '@/next/core/net/http';
import { platformPath, runtimePath } from '@/next/core/net/machine';
import type { MachineId, ProfileKey } from '@/next/protocol/v2';

const TIMEOUT_MS = 10_000;

export const SPEECH_KEYS = ['openai', 'yandex', 'yandex-folder'] as const;
export type SpeechKeyId = (typeof SPEECH_KEYS)[number];
/** Whose ChatGPT plan recognizes; '' for what the sign-in does not say. */
export interface ChatGPTAccount {
  readonly email: string;
  /** The plan as OpenAI names it: free, plus, pro… */
  readonly plan: string;
  /** When the sign-in was written on the machine; an older runtime does not say. */
  readonly at?: number;
}
/** chatgpt: the machine's Codex is signed in by a ChatGPT plan; an older runtime does not say, or not by whom. */
export type SpeechKeys = Readonly<Record<SpeechKeyId, ProfileKey>> & {
  readonly chatgpt?: boolean;
  readonly chatgptAccount?: ChatGPTAccount | null;
};

const TAIL = /^….{4}$/u;

const readKey = (v: unknown): ProfileKey | null => {
  if (typeof v !== 'object' || v === null) return null;
  const o = v as Record<string, unknown>;
  if (typeof o.configured !== 'boolean') return null;
  if (o.tail === null) return o.configured ? null : { configured: false, tail: null };
  if (typeof o.tail !== 'string' || !TAIL.test(o.tail)) return null;
  return { configured: o.configured, tail: o.tail };
};

const readAccount = (v: unknown): ChatGPTAccount | null => {
  if (typeof v !== 'object' || v === null) return null;
  const { email, plan, at } = v as Record<string, unknown>;
  return {
    email: typeof email === 'string' ? email : '',
    plan: typeof plan === 'string' ? plan : '',
    ...(typeof at === 'number' ? { at } : {}),
  };
};

export const readSpeechKeys = (v: unknown): SpeechKeys => {
  const keys = (v as { keys?: Record<string, unknown> } | null)?.keys;
  if (typeof keys !== 'object' || keys === null) throw new Error('not the speech keys');
  const out: Partial<Record<SpeechKeyId, ProfileKey>> = {};
  for (const id of SPEECH_KEYS) {
    const key = readKey(keys[id]);
    if (!key) throw new Error(`not a key: ${id}`);
    out[id] = key;
  }
  return {
    ...(out as Record<SpeechKeyId, ProfileKey>),
    chatgpt: (v as { chatgpt?: unknown }).chatgpt === true,
    chatgptAccount: readAccount((v as { chatgptAccount?: unknown }).chatgptAccount),
  };
};

const keysPath = (machine: MachineId, id?: SpeechKeyId) =>
  runtimePath(platformPath(id ? `/voice/keys/${id}` : '/voice/keys'), machine);

export const loadSpeechKeys = (machine: MachineId) => getPage(keysPath(machine), readSpeechKeys, TIMEOUT_MS);

export const putSpeechKey = (machine: MachineId, id: SpeechKeyId, key: string) =>
  sendBody('PUT', keysPath(machine, id), { key }, readSpeechKeys, TIMEOUT_MS);

export const deleteSpeechKey = (machine: MachineId, id: SpeechKeyId) =>
  sendPage('DELETE', keysPath(machine, id), readSpeechKeys, TIMEOUT_MS);
