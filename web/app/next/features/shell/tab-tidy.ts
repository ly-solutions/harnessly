// Chat tabs survive inactivity. Other pages time out, and chats needing attention move to the front.
import { gptTabKey } from '@/next/features/chatgpt/model';
import { parseRoute, ROUTE } from '@/next/routes/routes';
import { CHAT_STATUS, type TChatStatus } from '@/next/features/sidebar/types';

/** A tab left alone this long, with nothing in it for the person, goes. */
export const TAB_IDLE_MS = 15 * 60_000;
/** How often the strip looks for such tabs. */
export const TAB_SWEEP_MS = 60_000;

/** The chat a tab is: a chat's address, or a design edited with its chat. */
export const tabChatOf = (path: string): string | null => {
  const r = parseRoute(path);
  if (r.kind === ROUTE.chat) return r.id;
  if (r.kind === ROUTE.chatgpt) return gptTabKey(r.id, r.machine);
  if (r.kind === ROUTE.site && r.chat && r.edit) return r.chat;
  return null;
};

/** How much a tab wants the person: 0 an answer, 1 a reading, 2 nothing. */
export const RANK = { answer: 0, read: 1, none: 2 } as const;
export type TRank = (typeof RANK)[keyof typeof RANK];

const ANSWER = new Set<TChatStatus>([CHAT_STATUS.question, CHAT_STATUS.perm, CHAT_STATUS.plan]);
const READ = new Set<TChatStatus>([CHAT_STATUS.done, CHAT_STATUS.failed, CHAT_STATUS.stopped]);

export const rankOf = (status: TChatStatus | null): TRank => {
  if (status !== null && ANSWER.has(status)) return RANK.answer;
  if (status !== null && READ.has(status)) return RANK.read;
  return RANK.none;
};

export const isIdle = (tab: { path: string; leftAt: number | null }, now: number): boolean =>
  tab.leftAt !== null && now - tab.leftAt >= TAB_IDLE_MS && tabChatOf(tab.path) === null;

/**
 * Where a tab whose rank has just risen goes: behind the leading tabs that want the person as much or more. Null when
 * it is there already or further ahead.
 */
export const raiseIndex = (
  order: readonly string[],
  ranks: ReadonlyMap<string, TRank>,
  id: string,
): number | null => {
  const rank = ranks.get(id) ?? RANK.none;
  if (rank === RANK.none) return null;
  const from = order.indexOf(id);
  if (from < 0) return null;
  const rest = order.filter((x) => x !== id);
  let index = 0;
  while (index < rest.length && (ranks.get(rest[index]) ?? RANK.none) <= rank) index += 1;
  return index < from ? index : null;
};
