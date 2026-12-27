// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { clearPersonData } from '@/next/core/session';
import { flush } from '@/next/core/store';
import { addQuote, quotesStore } from '@/next/stores/quotes';
import { carriedNotesStore, carryNotes } from '@/next/stores/carried-notes';
import { fileSelectionStore } from '@/next/stores/file-selection';
import { favoritesStore } from '@/next/stores/favorites';
import { askBeside, useSideAsk } from '@/next/stores/side-ask';
import { revealMessage, useReveal } from '@/next/stores/reveal';
import { reportFileSelection } from '@/next/features/pane/report-selection';

const chat = 'tab-a';
const machine = 'm';
const selection = { kind: 'text' as const, label: 'title', content: 'first', place: 'line 1', what: 'text' };

afterEach(() => {
  cleanup();
  clearPersonData();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe('changing the owner of the page', () => {
  it('clears unsent context, pending navigation and favorites even for reused ids', () => {
    const screen = renderHook(() => ({ ask: useSideAsk(chat), reveal: useReveal(chat) }));
    act(() => {
      addQuote(chat, 'first', null);
      favoritesStore.set(machine, { groups: [], loose: [chat] });
      carryNotes(chat, [
        {
          n: 1,
          raw: 'first',
          label: 'test',
          comment: 'comment',
          page: 'page',
          element: 'box',
          design: null,
          board: null,
        },
      ]);
      askBeside(chat, 'first');
      revealMessage({ conv: chat, entryId: 'x:1#0', turnId: null });
      flush();
    });
    expect(screen.result.current.ask?.quote).toBe('first');
    expect(screen.result.current.reveal?.conv).toBe(chat);
    act(clearPersonData);
    expect(screen.result.current).toEqual({ ask: null, reveal: null });
    expect(quotesStore.has(chat)).toBe(false);
    expect(carriedNotesStore.has(chat)).toBe(false);
    expect(favoritesStore.has(machine)).toBe(false);
  });

  it('cancels the old selection report, leaving the new session free to select the same path', () => {
    vi.useFakeTimers();
    const fetch = vi.fn(async () => new Response(null));
    vi.stubGlobal('fetch', fetch);
    reportFileSelection(machine, chat, '/doc', selection);
    expect(fileSelectionStore.has(chat)).toBe(true);
    clearPersonData();
    expect(fileSelectionStore.has(chat)).toBe(false);
    vi.advanceTimersByTime(300);
    expect(fetch).not.toHaveBeenCalled();
    reportFileSelection(machine, chat, '/doc', { ...selection, content: 'second' });
    vi.advanceTimersByTime(300);
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(fetch).toHaveBeenCalledWith(
      expect.anything(),
      expect.objectContaining({ body: expect.stringContaining('second') }),
    );
  });
});
