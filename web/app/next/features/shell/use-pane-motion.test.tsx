// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import usePaneMotion, { paneExitMs, usePaneMax } from '@/next/features/shell/use-pane-motion';

interface IFake {
  target: HTMLElement;
  keyframes: Keyframe[];
  options: KeyframeAnimationOptions;
  cancel: ReturnType<typeof vi.fn>;
  progress: number;
  effect: { getComputedTiming: () => { progress: number } };
  finish: () => void;
  finished: Promise<Animation>;
}

const fakes: IFake[] = [];
const frames = new Map<number, FrameRequestCallback>();

const flushFrame = () => {
  const pending = [...frames.values()];
  frames.clear();
  act(() => pending.forEach((frame) => frame(0)));
};

const settled = () => {};

const setup = (media: Record<string, boolean> = {}) => {
  const stage = document.createElement('div');
  stage.className = 'hx-main__body';
  const feed = document.createElement('div');
  feed.className = 'hx-feed';
  const dock = document.createElement('div');
  dock.className = 'hx-dock';
  const side = document.createElement('div');
  side.className = 'hx-side';
  const pane = document.createElement('aside');
  pane.className = 'hx-pane';
  stage.append(feed, dock, side, pane);
  document.body.append(stage);
  vi.stubGlobal(
    'matchMedia',
    vi.fn((query: string) => ({ matches: media[query] ?? false })),
  );
  const geometry = { current: { span: 412, wideSpan: 1012 } };
  return { stage, feed, dock, side, pane, ref: { current: pane }, geometry };
};

beforeEach(() => {
  fakes.length = 0;
  frames.clear();
  let frameId = 0;
  vi.stubGlobal('requestAnimationFrame', (frame: FrameRequestCallback) => {
    frames.set(++frameId, frame);
    return frameId;
  });
  vi.stubGlobal('cancelAnimationFrame', (id: number) => frames.delete(id));
  HTMLElement.prototype.animate = vi.fn(function (this: HTMLElement, keyframes: Keyframe[], options) {
    let resolve: (value: Animation) => void = () => {};
    const finished = new Promise<Animation>((done) => {
      resolve = done;
    });
    const fake: IFake = {
      target: this,
      keyframes,
      options: options as KeyframeAnimationOptions,
      cancel: vi.fn(),
      progress: 0,
      effect: { getComputedTiming: () => ({ progress: fake.progress }) },
      finish: () => resolve(fake as unknown as Animation),
      finished,
    };
    fakes.push(fake);
    return fake as unknown as Animation;
  });
});

afterEach(() => {
  vi.unstubAllGlobals();
  document.body.replaceChildren();
});

describe('usePaneMotion', () => {
  it('moves nothing on the first render', () => {
    const { ref, geometry } = setup();
    renderHook(() => usePaneMotion(ref, true, geometry, true, true, settled));
    expect(fakes).toHaveLength(0);
  });

  it('opening slides the pane in from beyond the stage and brings the chat from where it stood', () => {
    const { ref, geometry, feed, dock, side, pane } = setup();
    const { rerender } = renderHook(({ open }) => usePaneMotion(ref, open, geometry, false, true, settled), {
      initialProps: { open: false },
    });
    rerender({ open: true });
    expect(fakes).toHaveLength(0);
    flushFrame();
    const of = (el: HTMLElement) => fakes.find((x) => x.target === el);
    // 400 wide and 12 from the edge: 412 to travel.
    expect(of(pane)?.keyframes).toEqual([
      { transform: 'translateX(412px)' },
      { transform: 'translateX(0px)' },
    ]);
    expect(of(feed)?.keyframes).toEqual([{ translate: '0px 0' }, { translate: '-206px 0' }]);
    expect(of(dock)?.keyframes[1]).toEqual({ translate: '-206px 0' });
    expect(of(side)?.keyframes[1]).toEqual({ translate: '-412px 0' });
    expect(of(pane)?.options).toMatchObject({ duration: 240, easing: 'cubic-bezier(0.22, 1, 0.36, 1)' });
  });

  it('reveals pane content at the end of the opening slide', async () => {
    const { ref, geometry, pane } = setup();
    const opened = vi.fn();
    const { rerender } = renderHook(({ open }) => usePaneMotion(ref, open, geometry, false, true, opened), {
      initialProps: { open: false },
    });
    rerender({ open: true });
    expect(pane.dataset.panim).toBe('pending');
    flushFrame();
    expect(pane.dataset.panim).toBe('true');
    expect(opened).not.toHaveBeenCalled();
    await act(async () => fakes.find((animation) => animation.target === pane)?.finish());
    expect(opened).toHaveBeenCalledOnce();
    expect(pane.dataset.panim).toBeUndefined();
  });

  it('closing sends the pane out and starts the chat the other way round', () => {
    const { ref, geometry, feed, pane } = setup();
    const { rerender } = renderHook(({ open }) => usePaneMotion(ref, open, geometry, true, true, settled), {
      initialProps: { open: true },
    });
    rerender({ open: false });
    flushFrame();
    const of = (el: HTMLElement) => fakes.find((x) => x.target === el);
    expect(of(pane)?.keyframes).toEqual([
      { transform: 'translateX(0px)' },
      { transform: 'translateX(412px)' },
    ]);
    expect(of(pane)?.options.fill).toBe('both');
    expect(of(feed)?.keyframes).toEqual([{ translate: '0px 0' }, { translate: '206px 0' }]);
  });

  it('a toggle in the middle cancels the slide that runs', () => {
    const { ref, geometry } = setup();
    const { rerender } = renderHook(({ open }) => usePaneMotion(ref, open, geometry, false, true, settled), {
      initialProps: { open: false },
    });
    rerender({ open: true });
    flushFrame();
    const first = [...fakes];
    first.forEach((slide) => {
      slide.progress = 0.5;
    });
    rerender({ open: false });
    flushFrame();
    for (const slide of first) expect(slide.cancel).toHaveBeenCalled();
    expect(fakes.at(-1)?.keyframes[0]).toEqual({ transform: 'translateX(206px)' });
  });

  it('skips the slide on the phone and with reduced motion', () => {
    const phone = setup({ '(max-width: 900px)': true });
    const a = renderHook(({ open }) => usePaneMotion(phone.ref, open, phone.geometry, false, true, settled), {
      initialProps: { open: false },
    });
    a.rerender({ open: true });
    expect(fakes).toHaveLength(0);
    a.unmount();
    document.body.replaceChildren();
    const calm = setup({ '(prefers-reduced-motion: reduce)': true });
    const b = renderHook(({ open }) => usePaneMotion(calm.ref, open, calm.geometry, false, true, settled), {
      initialProps: { open: false },
    });
    b.rerender({ open: true });
    expect(fakes).toHaveLength(0);
  });

  it('keeps the closing pane as long as its way out takes', () => {
    setup();
    expect(paneExitMs()).toBe(320);
    setup({ '(max-width: 900px)': true });
    expect(paneExitMs()).toBe(300);
    setup({ '(prefers-reduced-motion: reduce)': true });
    expect(paneExitMs()).toBe(0);
  });
});

describe('usePaneMax (HRN-1165)', () => {
  const maxSetup = (media: Record<string, boolean> = {}) => {
    const { pane, ref, geometry } = setup(media);
    const inner = document.createElement('div');
    inner.className = 'hx-browser';
    pane.append(inner);
    return { pane, inner, ref, geometry };
  };

  it('lays the content out once at the new width and moves only the edge, by clip-path', () => {
    const { pane, inner, ref, geometry } = maxSetup();
    const hook = renderHook(({ maxed }) => usePaneMax(ref, maxed, true, geometry), {
      initialProps: { maxed: false },
    });
    hook.rerender({ maxed: true });
    flushFrame();
    expect(pane.style.getPropertyValue('width')).toBe('1000px');
    expect(pane.style.getPropertyValue('--hx-inner-w')).toBe('1000px');
    const edge = fakes.find((f) => f.target === pane);
    expect(edge?.keyframes).toEqual([
      { clipPath: 'inset(0px 0px 0px 600px round 16px)' },
      { clipPath: 'inset(0px 0px 0px 0px round 16px)' },
    ]);
    // Nothing animates a width: no layout on the way.
    expect(fakes.some((f) => f.keyframes.some((k) => 'width' in k))).toBe(false);
    expect(fakes.find((f) => f.target === inner)?.keyframes).toEqual([{ opacity: 0 }, { opacity: 1 }]);
  });

  it('folding back keeps the wide box for the slide, the content already at its narrow width', () => {
    const { pane, ref, geometry } = maxSetup();
    const hook = renderHook(({ maxed }) => usePaneMax(ref, maxed, true, geometry), {
      initialProps: { maxed: true },
    });
    hook.rerender({ maxed: false });
    flushFrame();
    expect(pane.style.getPropertyValue('width')).toBe('1000px');
    expect(pane.style.getPropertyValue('--hx-inner-w')).toBe('400px');
    expect(fakes.find((f) => f.target === pane)?.keyframes).toEqual([
      { clipPath: 'inset(0px 0px 0px 0px round 16px)' },
      { clipPath: 'inset(0px 0px 0px 600px round 16px)' },
    ]);
  });

  it('does not animate with reduced motion', () => {
    const { pane, ref, geometry } = maxSetup({ '(prefers-reduced-motion: reduce)': true });
    const hook = renderHook(({ maxed }) => usePaneMax(ref, maxed, true, geometry), {
      initialProps: { maxed: false },
    });
    hook.rerender({ maxed: true });
    flushFrame();
    expect(fakes).toHaveLength(0);
    expect(pane.hasAttribute('data-resizing')).toBe(false);
  });
});
