// @vitest-environment jsdom
// the text over a page is laid out off the page: in it, every line measured made the browser restyle the whole document.
import { cleanup, render, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

const connected = vi.hoisted(() => [] as boolean[]);
vi.mock('pdfjs-dist', () => ({
  TextLayer: class {
    constructor(private readonly at: { container: HTMLElement }) {
      at.container.style.width = '100px';
    }
    async render() {
      for (const line of ['one', 'two']) {
        const span = document.createElement('span');
        span.textContent = line;
        this.at.container.append(span);
        connected.push(span.isConnected);
      }
    }
    cancel() {}
  },
}));

import { PdfCanvas } from '@/next/features/pane/pdf/pdf-page';

afterEach(cleanup);

it('puts the text over the page in whole, once it is laid out', async () => {
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
  const proxy = {
    getViewport: ({ scale }: { scale: number }) => ({ width: 100 * scale, height: 140 * scale }),
    render: () => ({ promise: Promise.resolve(), cancel: () => undefined }),
    streamTextContent: () => null,
  };
  const doc = { getPage: async () => proxy } as never;
  const onText = vi.fn();
  const { container } = render(<PdfCanvas doc={doc} page={0} width={200} text onText={onText} />);
  await waitFor(() => expect(onText).toHaveBeenCalledTimes(1));
  const host = container.querySelector<HTMLElement>('.hx-pdf__text');
  expect(connected).toEqual([false, false]);
  expect(onText).toHaveBeenCalledWith(0, host);
  expect(host?.textContent).toBe('onetwo');
  expect(host?.style.width).toBe('100px');
  expect(host?.style.getPropertyValue('--scale-factor')).toBe('2');
});
