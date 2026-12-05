// What the chat's delegated chats made, off GET …/made, where the runtime marks each thing with
// the subchat it came through: the merge requests go to the block under a finished task, and the rest stand under the
// card «Поручено» of the subchat that made them. Asked when the chat's agent is done and as its subchats move.
import { useEffect, useState } from 'react';
import { loadMade } from '@/next/commands/pages';
import type { TurnOutput } from '@/next/features/chat/types';
import type { ILiftedOutput } from '@/next/features/chat/delegation';
import type { ConvId, MachineId, MadeFrom, MadeItem, MadeKind, OutputKind } from '@/next/protocol/v2';
import { sameKey } from '@/next/features/pane/made-model';
import { hasFeature } from '@/next/stores/machines';

const NONE: readonly MadeItem[] = [];
/** The pause after a subchat moved before the list is asked again. */
export const INHERITED_DEBOUNCE_MS = 1000;

/** Two answers of …/made that say the same: the items are plain data off the wire. */
const sameMade = (a: readonly MadeItem[], b: readonly MadeItem[]): boolean =>
  a.length === b.length && a.every((item, index) => JSON.stringify(item) === JSON.stringify(b[index]));

/** The card a made thing is in the feed: a document or a board is a page of the portal, a design is its id, a file
 *  handed over is its path. */
const OUTPUT_OF = {
  doc: 'artifact',
  board: 'artifact',
  design: 'design',
  task: 'task',
  mr: 'mr',
  stand: 'stand',
  commit: 'commit',
  file: 'delivery',
} as const satisfies Record<MadeKind, OutputKind>;

const actuallyMade = (item: MadeItem) =>
  !item.readOnly && ((item.kind !== 'doc' && item.kind !== 'board') || item.written === true);

/** What one subchat and its descendants made. */
export const subchatOutputs = (items: readonly MadeItem[], subchat: string): TurnOutput[] =>
  items
    .filter(
      (item): item is MadeItem & { from: MadeFrom } =>
        actuallyMade(item) && item.from?.kind === 'subchat' && (item.from.viaId ?? item.from.id) === subchat,
    )
    .map((item) => {
      const { via, ...output } = outputOf(item);
      return via.id === subchat ? output : { ...output, via };
    });

/** A turn of the chat as the lifting needs it: its key in the feed and when it ran (endedAt null: still running). */
export interface ITurnSpan {
  key: string;
  startedAt: number;
  endedAt: number | null;
}

/** The made thing as a card of the feed, with who made it for the mark «из подчата …». */
const outputOf = (item: MadeItem & { from: MadeFrom }): ILiftedOutput => {
  const output: ILiftedOutput = {
    kind: OUTPUT_OF[item.kind],
    op: item.op,
    ref: item.ref,
    title: item.title,
    via: item.from,
    ...(item.written ? { written: true } : {}),
  };
  return item.kind === 'file' ? { ...output, name: item.ref.slice(item.ref.lastIndexOf('/') + 1) } : output;
};

/** Delegated work stays with the turn that launched the direct subchat. Tools in the current
 * chat's own subagents are assigned by the time they produced their result. */
export const liftedByTurn = (
  items: readonly MadeItem[],
  turns: readonly ITurnSpan[],
  delegatedAt?: ReadonlyMap<string, number>,
): Map<string, ILiftedOutput[]> => {
  const out = new Map<string, ILiftedOutput[]>();
  if (turns.length === 0) return out;
  const ordered = [...turns].sort((a, b) => a.startedAt - b.startedAt);
  const latest = new Map<string, MadeItem & { from: MadeFrom }>();
  for (const item of items) {
    if (!item.from || !actuallyMade(item)) continue;
    const key = sameKey(item);
    const seen = latest.get(key);
    if (!seen || item.at > seen.at) latest.set(key, { ...item, from: item.from });
  }
  for (const item of latest.values()) {
    const spawn = delegatedAt?.get(item.from.viaId ?? item.from.id);
    const turn =
      item.from.kind === 'subchat' && delegatedAt
        ? ordered.find(
            (t) => spawn !== undefined && t.startedAt <= spawn && (t.endedAt === null || spawn <= t.endedAt),
          )
        : (ordered.find((t) => t.endedAt === null || t.endedAt >= item.at) ?? ordered[ordered.length - 1]);
    if (!turn) continue;
    const list = out.get(turn.key) ?? [];
    list.push(outputOf(item));
    out.set(turn.key, list);
  }
  return out;
};

/**
 * The things the chat inherits. `on`: there is a reason to ask (the agent is done, or the chat delegated); `moved`
 * changes as the chat and its subchats move, and each change asks again a second later.
 */
export const useInheritedMade = (
  machine: MachineId,
  conv: ConvId,
  on: boolean,
  moved: string,
): readonly MadeItem[] => {
  const [made, setMade] = useState<{ conv: ConvId; list: readonly MadeItem[] }>({ conv, list: NONE });
  const announced = hasFeature(machine, 'made');
  useEffect(() => {
    if (!on || !announced) return;
    let live = true;
    const timer = window.setTimeout(() => {
      void loadMade(machine, conv).then((outcome) => {
        if (!live || !('ok' in outcome)) return;
        const list = outcome.value.items.filter((item) => item.from);
        // The same answer keeps the same list: a new one, even empty, redraws every turn of the feed.
        setMade((current) =>
          current.conv === conv && sameMade(current.list, list)
            ? current
            : { conv, list: list.length ? list : NONE },
        );
      });
    }, INHERITED_DEBOUNCE_MS);
    return () => {
      live = false;
      window.clearTimeout(timer);
    };
  }, [machine, conv, on, announced, moved]);
  return made.conv === conv ? made.list : NONE;
};
