import { EDGE, type TEdge } from '@/next/ui/use-drag';

const KEY = 'hx-next:project-order';

export const readProjectOrder = (): readonly string[] => {
  try {
    const value: unknown = JSON.parse(localStorage.getItem(KEY) ?? '[]');
    return Array.isArray(value) ? value.filter((id): id is string => typeof id === 'string') : [];
  } catch {
    return [];
  }
};

export const keepProjectOrder = (order: readonly string[]): void => {
  try {
    localStorage.setItem(KEY, JSON.stringify(order));
  } catch {
    // When storage is unavailable, the order holds for this page.
  }
};

/** Projects without a saved position follow the saved ones, in the order they came. */
export const orderProjects = <T extends { id: string }>(
  projects: readonly T[],
  order: readonly string[],
): readonly T[] => {
  if (order.length === 0) return projects;
  const rank = new Map(order.map((id, i) => [id, i]));
  const position = (id: string) => rank.get(id) ?? order.length;
  return [...projects].sort((a, b) => position(a.id) - position(b.id));
};

/** Keep positions for projects that may be temporarily absent, for example on a disconnected machine. */
export const placeProject = (
  order: readonly string[],
  shown: readonly string[],
  source: string,
  target: string,
  edge: TEdge,
): readonly string[] | null => {
  const from = shown.indexOf(source);
  const at = shown.indexOf(target);
  if (from < 0 || at < 0 || from === at) return null;
  if (edge === EDGE.before ? from === at - 1 : from === at + 1) return null;
  const next = [...new Set([...order, ...shown])].filter((id) => id !== source);
  next.splice(next.indexOf(target) + (edge === EDGE.after ? 1 : 0), 0, source);
  return next;
};
