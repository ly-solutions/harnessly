// The person's edit of an earlier message, from the first key to the machine's word: the words are kept with the other
// drafts (a closed editor, a reload), and what was sent is followed to its end however long the machine takes, under
// one opId, so a second press never does it twice.
import { rewind, settleLong, undoRewind, unanswered } from '@/next/commands';
import { failureText } from '@/next/bindings/outcome';
import { pageClock } from '@/next/core/clock';
import { uuidv7 } from '@/next/core/ids';
import { t } from '@/next/i18n';
import type { ConvId, MachineId, TurnId } from '@/next/protocol/v2';
import { feedStore } from '@/next/stores/conversation';
import { clearDraft, draftsStore, setDraft, type ScreenDraftKey } from '@/next/stores/drafts';

const keysOf = (conv: ConvId): ScreenDraftKey => `screen:rewind:${conv}:`;
/** A screen's own draft: it stays on this device. */
const editKey = (conv: ConvId, turn: TurnId): ScreenDraftKey => `${keysOf(conv)}${turn}`;

/** The opId of an edit is good for its repeat this long; the machine keeps its answers longer. */
const RESEND_MS = 10 * 60_000;

/** What the last done edit of a chat said: its undo puts it back into the editor. */
const lastSent = new Map<ConvId, { turn: TurnId; text: string }>();

/** The words of an edit the person left; null when there is none. */
export const editDraft = (conv: ConvId, turn: TurnId): string | null =>
  draftsStore.get(editKey(conv, turn))?.text ?? null;

/** Keeps the words of an edit; null forgets them. */
export function keepEdit(conv: ConvId, turn: TurnId, text: string | null): void {
  const k = editKey(conv, turn);
  if (text === null) clearDraft(k);
  else setDraft(k, { ...draftsStore.get(k), text, attachments: [] });
}

/** How many turns a rewind to `turn` leaves behind, as the feed on screen has them; null when it is not there. */
export function turnsFrom(conv: ConvId, turn: TurnId): number | null {
  const turns = (feedStore.get(conv)?.rows ?? []).filter((row) => row.k === 'turn');
  const at = turns.findIndex((row) => row.id === turn);
  return at < 0 ? null : turns.length - at;
}

/** Sends the edit and resolves when the chat goes on from it; rejects with the words of why it does not. */
export async function sendEdit(
  machine: MachineId,
  conv: ConvId,
  turn: TurnId,
  text: string,
  files: boolean,
  closed: () => boolean,
): Promise<void> {
  const k = editKey(conv, turn);
  const have = draftsStore.get(k);
  const now = pageClock().now();
  const was = have?.sent;
  const same = was && was.text === text && was.files === files && now - was.at < RESEND_MS;
  const opId = same ? was.opId : uuidv7();
  setDraft(k, { text: have?.text || text, attachments: [], sent: { opId, text, files, at: now } });
  const end = await settleLong(rewind(machine, conv, turn, text, files, opId), closed);
  if (end.k === 'done') {
    lastSent.set(conv, { turn, text });
    clearDraft(k);
    return;
  }
  const lost = unanswered(end.failure);
  const left = draftsStore.get(k);
  // The machine said no: the next press is another command.
  if (!lost && left?.sent?.opId === opId) setDraft(k, { text: left.text, attachments: [] });
  throw new Error(lost ? t('next.rewind.sendLost') : failureText(end.failure));
}

/** Takes the last rewind back; its words wait in the editor of the message it had replaced. */
export async function undoEdit(machine: MachineId, conv: ConvId): Promise<void> {
  const end = await settleLong(undoRewind(machine, conv));
  if (end.k === 'failed') throw new Error(failureText(end.failure));
  // The turns are back: an edit sent before is no longer done, so none of its opIds may answer for a new one.
  for (const k of [...draftsStore.keys()]) {
    const d = draftsStore.get(k);
    if (d?.sent && k.startsWith(keysOf(conv))) setDraft(k, { text: d.text, attachments: [] });
  }
  const last = lastSent.get(conv);
  lastSent.delete(conv);
  if (last && editDraft(conv, last.turn) === null) keepEdit(conv, last.turn, last.text);
}
