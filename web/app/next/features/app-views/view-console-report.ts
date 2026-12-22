// The console of a view for the preview's DevTools (preview_console): the shim of the view's page posts it here
// (bridge-shim.js), since the view's own policy lets it send nothing, and the page hands it to the machine under the
// slot the view is shown in. The view can post anything and as fast as it likes: a slot sends one bounded request a
// second, and the machine checks every line.
import { reportViewConsole } from '@/next/features/app-views/api';
import type { MachineId } from '@/next/protocol/v2';

export const VIEW_CONSOLE_FLUSH_MS = 1000;
/** How many lines one request carries; more that came while it waited are dropped. */
export const VIEW_CONSOLE_BATCH = 100;
/** The longest text of a line and of its stack, in characters. */
export const VIEW_CONSOLE_TEXT = 4000;

/** The lines of a view's message; anything else is null. */
export const viewConsoleOf = (data: unknown): object[] | null => {
  if (typeof data !== 'object' || data === null) return null;
  const lines = (data as { hlViewConsole?: unknown }).hlViewConsole;
  return Array.isArray(lines)
    ? lines.slice(0, VIEW_CONSOLE_BATCH).filter((l): l is object => typeof l === 'object' && l !== null)
    : null;
};

const cut = (v: unknown) => (typeof v === 'string' ? v.slice(0, VIEW_CONSOLE_TEXT) : undefined);

const waiting = new Map<string, object[]>();

export const queueViewConsole = (
  machine: MachineId,
  slot: string,
  lines: readonly object[],
  send: typeof reportViewConsole = reportViewConsole,
): void => {
  const key = `${machine}|${slot}`;
  let queue = waiting.get(key);
  if (queue === undefined) {
    queue = [];
    waiting.set(key, queue);
    setTimeout(() => {
      const events = waiting.get(key) ?? [];
      waiting.delete(key);
      if (events.length > 0) void send(machine, slot, events).catch(() => undefined);
    }, VIEW_CONSOLE_FLUSH_MS);
  }
  for (const line of lines) {
    if (queue.length >= VIEW_CONSOLE_BATCH) return;
    const { level, source, at, text, stack } = line as Record<string, unknown>;
    // Only the fields of a console line, and each of them short: the message is the view's.
    if (typeof level !== 'string' || typeof source !== 'string') continue;
    queue.push({
      kind: 'console',
      level: level.slice(0, 20),
      source: source.slice(0, 20),
      at: typeof at === 'number' ? at : undefined,
      text: cut(text),
      stack: cut(stack),
    });
  }
};
