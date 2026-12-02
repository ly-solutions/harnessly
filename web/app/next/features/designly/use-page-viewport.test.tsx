// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { usePageViewport } from '@/next/features/designly/use-page-viewport';

const personal = { device: 's24', size: null, rot: true };
const stretched = { device: 'fill', size: { w: 920, h: 640 }, rot: false };

describe('opening a page on its designated device', () => {
  it('starts fresh on each visit while permitting a manual device or custom size during it', () => {
    const { result, rerender } = renderHook(({ page, preset }) => usePageViewport(page, preset, personal), {
      initialProps: { page: 'A', preset: 'ip15' },
    });
    expect(result.current.viewport).toEqual({ device: 'ip15', size: null, rot: false });
    act(() => result.current.change(stretched));
    rerender({ page: 'A', preset: 'ip15' });
    expect(result.current.viewport).toEqual(stretched);
    expect(result.current.personal).toEqual(personal);
    rerender({ page: 'B', preset: 'ip15' });
    expect(result.current.viewport.device).toBe('ip15');
    rerender({ page: 'A', preset: 'ip15' });
    expect(result.current.viewport.size).toBeNull();
  });
  it('keeps the personal view across unconfigured pages and restores it when a preset is cleared', () => {
    const { result, rerender } = renderHook(({ page, preset }) => usePageViewport(page, preset, personal), {
      initialProps: { page: 'A', preset: '' },
    });
    act(() => result.current.change(stretched));
    rerender({ page: 'B', preset: 'unknown-preset' });
    expect(result.current.viewport).toEqual(stretched);
    rerender({ page: 'B', preset: 'ipad' });
    expect(result.current.viewport).toEqual({ device: 'ipad', size: null, rot: false });
    rerender({ page: 'B', preset: '' });
    expect(result.current.viewport).toEqual(stretched);
  });
});
