// The search box and the «Сортировка» chips over a list, on the shared state of ./sort (the address keeps it). It is
// drawn only inside the lively hub (`ui.hx.live`): without the flag the lists look as they did.
import './styles/tools.css';
import { useParams, nextSort, readSort, type SortState } from './sort';

export interface SortKey {
  id: string;
  label: string;
  /** The direction a first click starts with. */
  first?: 'asc' | 'desc';
}

/** The sort and the search of a screen as state of the address: `keys` are the ids a link may carry. */
export const useListView = (keys: readonly SortKey[], fallback: SortState) => {
  const p = useParams();
  const ids = keys.map((k) => k.id);
  const sort = readSort(p.search, ids, fallback);
  const q = p.get('q') ?? '';
  return {
    sort,
    q,
    setQ: (v: string) => p.set({ q: v }),
    pick: (id: string) => {
      const n = nextSort(sort, id, keys.find((k) => k.id === id)?.first ?? 'desc');
      p.set({ sort: n.key, dir: n.dir });
    },
    reset: () => p.set({ q: null, sort: null, dir: null }),
    touched: q !== '' || p.get('sort') !== null,
  };
};
