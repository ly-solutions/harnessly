// The person's edit of an earlier message, from the first key to the machine's word: the words are kept with the other
// drafts (a closed editor, a reload), and what was sent is followed to its end however long the machine takes, under
// one opId, so a second press never does it twice.
import { rewind, settleLong, undoRewind, unanswered } from '@/next/commands';
import { failureText } from '@/next/bindings/outcome';
import { pageClock } from '@/next/core/clock';
import { uuidv7 } from '@/next/core/ids';
import { createKeyedStore, flush, useKey } from '@/next/core/store';
import type { RewindSending } from '@/next/features/chat/rewind';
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

/** The edits of a chat that are on their way, or did not go: they outlive the editor and the chat's screen. */
type Sends = Readonly<Record<TurnId, { opId: string; state: RewindSending }>>;
const sendsStore = createKeyedStore<ConvId, Sends>();

const setSends = (conv: ConvId, next: Sends): void => {
  if (Object.keys(next).length > 0) sendsStore.set(conv, next);
  else sendsStore.delete(conv);
  // A second press must find the first one, not a frame later.
  flush();
};
const dropSend = (conv: ConvId, turn: TurnId): void =>
  setSends(
    conv,
    Object.fromEntries(Object.entries(sendsStore.get(conv) ?? {}).filter(([id]) => id !== turn)),
  );

/** How the edit of a message goes; null when it was not sent, or is done. */
export const editSending = (conv: ConvId, turn: TurnId): RewindSending | null =>
  sendsStore.get(conv)?.[turn]?.state ?? null;
export const useEditSends = (conv: ConvId): Sends | undefined => useKey(sendsStore, conv);

/** The person has seen why an edit did not go. */
export function seenEdit(conv: ConvId, turn: TurnId): void {
  if (editSending(conv, turn)?.k === 'failed') dropSend(conv, turn);
}

/** How many editors of an edit are on screen: with none the person has left, whichever way. */
const watching = new Map<ScreenDraftKey, number>();
export function watchEdit(conv: ConvId, turn: TurnId): () => void {
  const k = editKey(conv, turn);
  watching.set(k, (watching.get(k) ?? 0) + 1);
  return () => {
    const left = (watching.get(k) ?? 1) - 1;
    if (left > 0) watching.set(k, left);
    else watching.delete(k);
  };
}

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

/**
 * Sends the edit and resolves when the chat goes on from it; rejects with the words of why it does not, which
 * editSending keeps for a person who was not there to see it. What the machine never got is not sent any more once no
 * editor of it is on screen.
 */
export async function sendEdit(
  machine: MachineId,
  conv: ConvId,
  turn: TurnId,
  text: string,
  files: boolean,
): Promise<void> {
  const k = editKey(conv, turn);
  const have = draftsStore.get(k);
  const now = pageClock().now();
  const was = have?.sent;
  const same = was && was.text === text && was.files === files && now - was.at < RESEND_MS;
  const opId = same ? was.opId : uuidv7();
  setDraft(k, { text: have?.text || text, attachments: [], sent: { opId, text, files, at: now } });
  const put = (state: RewindSending) => setSends(conv, { ...sendsStore.get(conv), [turn]: { opId, state } });
  put({ k: 'busy', files, since: now });
  const end = await settleLong(rewind(machine, conv, turn, text, files, opId), () => !watching.has(k));
  // Taken back before the page heard its end: the words wait in the editor again, and this answer is not about them.
  if (sendsStore.get(conv)?.[turn]?.opId !== opId) return;
  const left = draftsStore.get(k);
  const ours = left?.sent?.opId === opId;
  if (end.k === 'done') {
    lastSent.set(conv, { turn, text });
    if (ours && left.text.trim() === text) clearDraft(k);
    // Words written after these were sent: they stay, as another edit.
    else if (ours) setDraft(k, { text: left.text, attachments: [] });
    dropSend(conv, turn);
    return;
  }
  const lost = unanswered(end.failure);
  // The machine said no: the next press is another command.
  if (!lost && ours) setDraft(k, { text: left.text, attachments: [] });
  const reason = lost ? t('next.rewind.sendLost') : failureText(end.failure);
  put({ k: 'failed', reason });
  throw new Error(reason);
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
  // Nor is what was not known of them, or their late answer, about the turns that are back.
  setSends(conv, {});
  const last = lastSent.get(conv);
  lastSent.delete(conv);
  if (last && editDraft(conv, last.turn) === null) keepEdit(conv, last.turn, last.text);
}
