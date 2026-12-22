// @vitest-environment jsdom
import { renderHook } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { railFits, useRailRoom } from '@/next/features/background/rail-room';

const base = { feedMax: 760, feedPad: 32, rail: 320 };

describe('railFits', () => {
  it('fits on a wide stage and not on a narrow one', () => {
    expect(railFits({ ...base, stage: 1600, pane: 0 })).toBe(true);
    expect(railFits({ ...base, stage: 1200, pane: 0 })).toBe(false);
  });

  it('is exactly the chat column, the gap and the column', () => {
    // The column is centred: (stage - 760) / 2 is free at each side, and the column needs its width, the edge and the gap.
    const need = 760 + 2 * (320 + 16 + 12);
    expect(railFits({ ...base, stage: need, pane: 0 })).toBe(true);
    expect(railFits({ ...base, stage: need - 1, pane: 0 })).toBe(false);
  });

  it('counts what the pane leaves of the stage', () => {
    expect(railFits({ ...base, stage: 1600, pane: 400 })).toBe(false);
    expect(railFits({ ...base, stage: 2400, pane: 400 })).toBe(true);
  });

  it('does not fit when the chat column is squeezed below its widest', () => {
    expect(railFits({ ...base, stage: 700, pane: 0 })).toBe(false);
  });
});

describe('useRailRoom', () => {
  afterEach(() => {
    document.body.replaceChildren();
    vi.unstubAllGlobals();
  });

  /** The chat's stage with the column in its scrolling box, as the page draws it; the widths are the layout's. */
  const chat = (width: number, pane = false): HTMLElement => {
    vi.stubGlobal('matchMedia', () => ({
      matches: false,
      addEventListener: () => {},
      removeEventListener: () => {},
    }));
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe() {}
        disconnect() {}
      },
    );
    document.body.innerHTML = `<div class="hx-stage" ${pane ? 'data-pane="true"' : ''}>
      <div class="hx-feed" style="padding-left: 32px"><div class="hx-feed__inner" style="max-width: 760px"></div></div>
      <div class="hx-col"><aside class="hx-side"></aside></div>
    </div>`;
    const el = (name: string) => document.querySelector<HTMLElement>(name)!;
    Object.defineProperty(el('.hx-stage'), 'clientWidth', { value: width });
    Object.defineProperty(el('.hx-col'), 'clientWidth', { value: 376 });
    Object.defineProperty(el('.hx-side'), 'offsetWidth', { value: 320 });
    // What a browser answers: the box is positioned, so it is the column's offset parent.
    Object.defineProperty(el('.hx-side'), 'offsetParent', { value: el('.hx-col') });
    return el('.hx-side');
  };

  it('counts the room by the stage of the chat, not by the box the column scrolls in', () => {
    const wide = chat(1680);
    expect(renderHook(() => useRailRoom(wide)).result.current).toEqual({ room: true, pane: false });
    const narrow = chat(1200);
    expect(renderHook(() => useRailRoom(narrow)).result.current).toEqual({ room: false, pane: false });
  });

  it('knows the right pane is open: the stage carries it', () => {
    const rail = chat(1680, true);
    expect(renderHook(() => useRailRoom(rail)).result.current.pane).toBe(true);
  });
});
