// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { useFileDrop } from '@/next/features/composer/use-file-drop';

it('hands a multi-file drop to one visible field in the same event without reading bytes', () => {
  const hidden = document.createElement('div');
  hidden.checkVisibility = () => false;
  const hiddenTake = vi.fn();
  const take = vi.fn();
  const otherTake = vi.fn();
  renderHook(() => useFileDrop(hiddenTake, { current: hidden }));
  renderHook(() => useFileDrop(take));
  renderHook(() => useFileDrop(otherTake));
  const files = [new File(['a'], 'a.txt'), new File(['b'], 'b.txt')];
  const reads = files.map((file) => vi.spyOn(file, 'arrayBuffer'));
  const drop = new Event('drop', { cancelable: true });
  Object.defineProperty(drop, 'dataTransfer', { value: { types: ['Files'], files } });

  act(() => {
    window.dispatchEvent(drop);
  });

  expect(drop.defaultPrevented).toBe(true);
  expect(take).toHaveBeenCalledExactlyOnceWith(files);
  expect(hiddenTake).not.toHaveBeenCalled();
  expect(otherTake).not.toHaveBeenCalled();
  for (const read of reads) expect(read).not.toHaveBeenCalled();
});
