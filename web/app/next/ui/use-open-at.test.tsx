// @vitest-environment jsdom
import { cleanup, fireEvent, render } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { useOpenAt } from '@/next/ui/use-open-at';

const seen: string[] = [];
let grow: () => void = () => undefined;

beforeEach(() => {
  seen.length = 0;
  Element.prototype.scrollIntoView = function (this: Element) {
    seen.push(this.id);
  };
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(changed: () => void) {
        grow = changed;
      }
      observe() {}
      disconnect() {
        grow = () => undefined;
      }
    },
  );
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const Page = ({ at }: { at: string | null }) => {
  useOpenAt(at);
  return (
    <div>
      <h2 id="first">First</h2>
      <h2 id="second">Second</h2>
    </div>
  );
};

it('opens at the part and stays there while the page loads, until the person takes over', () => {
  render(<Page at="second" />);
  expect(seen).toEqual(['second']);
  grow();
  expect(seen).toEqual(['second', 'second']);
  fireEvent.wheel(window);
  grow();
  expect(seen).toHaveLength(2);
});

it('leaves a page without a part at its top', () => {
  render(<Page at={null} />);
  grow();
  expect(seen).toEqual([]);
});
