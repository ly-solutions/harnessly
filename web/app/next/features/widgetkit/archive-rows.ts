// What the `archive` card shows: the chats an agent proposes to put away, as they are now on this page (the agent
// names a chat and says how it ended; the title, the pin and the last message are the page's own).
import { conversationsStore } from '@/next/stores/conversations';
import type { ConvId } from '@/next/protocol/v2';
import type { IWArchivePropsItemsItem } from './primitives.gen';

interface IChatFacts {
  title: string;
  activity: number;
  pinned: boolean;
  gone: boolean;
}

export interface IArchiveRow {
  id: string;
  title: string;
  note: string;
  activity: number;
  /** ready is ticked; fresh (written in since the agent read it) and pinned wait for the person's own tick. */
  state: 'ready' | 'fresh' | 'pinned' | 'archived';
}

export const chatFacts = (items: readonly IWArchivePropsItemsItem[]) =>
  items.map((item): IChatFacts | null => {
    const chat = conversationsStore.get(item.chat as ConvId);
    return chat
      ? {
          title: chat.title,
          activity: Math.max(1, chat.lastActivityAt, chat.lastPromptAt),
          pinned: chat.pinned,
          gone: !!chat.historyGone,
        }
      : null;
  });

export const sameFacts = (a: readonly (IChatFacts | null)[], b: readonly (IChatFacts | null)[]) =>
  a.length === b.length &&
  a.every((x, i) => {
    const y = b[i];
    return (
      x === y ||
      (!!x &&
        !!y &&
        x.title === y.title &&
        x.activity === y.activity &&
        x.pinned === y.pinned &&
        x.gone === y.gone)
    );
  });

/** The rows in the agent's order, the ones it would not tick by itself last; missing counts the chats not on this page. */
export function archiveRows(
  items: readonly IWArchivePropsItemsItem[],
  facts: readonly (IChatFacts | null)[],
  marks: ReadonlyMap<string, number>,
  readAt: number,
) {
  const rows: IArchiveRow[] = [];
  let missing = 0;
  items.forEach((item, i) => {
    const chat = facts[i];
    if (!chat) {
      missing++;
      return;
    }
    const mark = marks.get(item.chat) ?? 0;
    // One that cannot go on is in the archive by itself: there is nothing to put away, and nothing to bring back.
    if (chat.gone && !chat.pinned) return;
    let state: IArchiveRow['state'] = 'ready';
    if (mark < 0 && chat.activity <= -mark) state = 'archived';
    else if (chat.pinned) state = 'pinned';
    else if (chat.activity > readAt) state = 'fresh';
    rows.push({ id: item.chat, title: chat.title, note: item.note ?? '', activity: chat.activity, state });
  });
  const archived = rows.filter((row) => row.state === 'archived');
  const left = [
    ...rows.filter((row) => row.state === 'ready'),
    ...rows.filter((row) => row.state === 'fresh' || row.state === 'pinned'),
  ];
  return { archived, left, missing };
}
