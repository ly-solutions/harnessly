// A sign-in of Codex made away from this page (another device, another tab, the machine's terminal): what waits for one
// here asks the machine whose sign-in it holds and since when, and hears of a new one as of one made on this page.
import { useEffect, useRef } from 'react';
import { loadSpeechKeys, type SpeechKeys } from '@/next/features/providers/speech-keys';
import type { MachineId } from '@/next/protocol/v2';
import { noteVoiceLogin, VOICE_LOGIN, type VoiceLoginWhy } from '@/next/stores/voice-login';

/** While the sheet is open the person looks at it; a recording that waits is asked about less often. */
export const WATCH_SHEET_MS = 4_000;
export const WATCH_TAKE_MS = 15_000;

/** The sign-in as this page tells it from another: when it was written, '' for none. A runtime that does not say when
 *  gives the same mark for all, so a page only sees there one appear where there was none. */
const markOf = (keys: SpeechKeys): string =>
  keys.chatgpt ? String(keys.chatgptAccount?.at ?? 'signed-in') : '';

/** Per machine: the sign-in the page has already dealt with, refused or used. */
const known = new Map<MachineId, string>();
/** Refusals whose sign-in is still being asked for: nothing is compared before that. */
const noting = new Map<MachineId, Promise<void>>();

/** The sign-in these keys tell of is no news any more. */
export const knowVoiceLogin = (machine: MachineId, keys: SpeechKeys) => void known.set(machine, markOf(keys));

/** The voice was refused just now for want of a sign-in that works: the one the machine holds is not the way on. */
export const noteVoiceRefusal = (machine: MachineId): Promise<void> => {
  const asked = loadSpeechKeys(machine).then((res) => {
    if ('ok' in res) knowVoiceLogin(machine, res.value);
    if (noting.get(machine) === asked) noting.delete(machine);
  });
  noting.set(machine, asked);
  return asked;
};

/** While `why` names what is missing, looks for a new sign-in: at once, every `everyMs` and when the person comes back
 *  to the page. The page hears of it by noteVoiceLogin, the caller by `onNew`. */
export const useVoiceLoginWatch = (
  machine: MachineId | null,
  why: VoiceLoginWhy | null,
  everyMs: number,
  onNew?: () => void,
) => {
  const told = useRef(onNew);
  useEffect(() => {
    told.current = onNew;
  });
  useEffect(() => {
    if (machine === null || why === null) return;
    let live = true;
    let asking = false;
    // The account is to be changed: the one that is there when the person comes for that is not news.
    let first = why === VOICE_LOGIN.change;
    const look = async () => {
      if (asking || document.visibilityState === 'hidden') return;
      asking = true;
      await noting.get(machine);
      const res = await loadSpeechKeys(machine);
      asking = false;
      if (!live || !('ok' in res)) return;
      const mark = markOf(res.value);
      const was = first ? mark : (known.get(machine) ?? (why === VOICE_LOGIN.missing ? '' : mark));
      first = false;
      known.set(machine, mark);
      if (mark === '' || mark === was) return;
      noteVoiceLogin(machine);
      told.current?.();
    };
    const ask = () => void look();
    ask();
    const timer = setInterval(ask, everyMs);
    document.addEventListener('visibilitychange', ask);
    window.addEventListener('pageshow', ask);
    return () => {
      live = false;
      clearInterval(timer);
      document.removeEventListener('visibilitychange', ask);
      window.removeEventListener('pageshow', ask);
    };
  }, [machine, why, everyMs]);
};
