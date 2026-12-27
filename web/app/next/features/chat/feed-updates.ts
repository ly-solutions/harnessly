import type { FeedItem, TurnItem } from '@/next/features/chat/types';

// A live reply can become a step as soon as the agent calls another tool. Its identity stays
// the same. Looking at the tail avoids scanning the history when a tool updates or the clock ticks.
export const lastWords = (item: TurnItem) =>
  item.answer ??
  (item.turn.status === 'live'
    ? item.steps?.findLast((entry) => entry.t === 'say' || entry.t === 'user' || entry.t === 'peer')
    : null);

// Prepending a page, a tool call, or confirming an outgoing message doesn't mean a new message.
export const lastMessage = (item?: FeedItem): string => {
  if (!item) return '';
  if (item.kind === 'outgoing') return item.message.clientId;
  if (item.kind !== 'turn') return item.key;
  const words = lastWords(item);
  if (words) return item.key + '/' + (words.id ?? 'answer');
  return item.prompt?.clientId ?? item.key;
};
