// @vitest-environment jsdom
import { act, cleanup, fireEvent, render } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useRef, useState } from 'react';
import CommentsLayer, {
  CommentsLayerInfo,
  commentAnchors,
} from '@/next/features/designly/panel/comments-layer';
import { SiteCommentsContext, type ISiteComments } from '@/next/features/designly/panel/use-site-comments';
import type { IThread } from '@/next/features/designly/panel/api';
import { fetchGuestComments } from '@/next/features/designly/access/api';

const guestThread: IThread = {
  root: {
    id: 'g-7',
    board: 'slides/01.html',
    parent: '',
    x: 40,
    y: 200,
    block: 'section.hero > h1.title',
    label: 'Главный заголовок',
    text: 'Сделать шрифт крупнее',
    by: { name: 'Ольга', email: '' },
    byAgent: false,
    guest: true,
    at: '2026-12-04T10:00:00Z',
    resolved: false,
    mentions: [],
    agent: false,
    reactions: [],
    drawing: null,
  },
  replies: [],
};

const Harness = ({
  threads,
  postMessage,
  board = 'slides/01.html',
  add = async () => null,
  placing = false,
}: {
  threads: IThread[];
  postMessage: ReturnType<typeof vi.fn>;
  board?: string;
  add?: ISiteComments['add'];
  placing?: boolean;
}) => {
  const [open, setOpen] = useState<string | null>(null);
  const frameRef = useRef<HTMLIFrameElement | null>(null);
  const store: ISiteComments = {
    threads,
    boardThreads: (b) => threads.filter((th) => th.root.board === b),
    open,
    setOpen,
    add,
    reply: async () => false,
    resolve: () => {},
    react: () => {},
    placing,
    setPlacing: () => {},
    shown: true,
    setShown: () => {},
  };
  return (
    <SiteCommentsContext value={store}>
      <CommentsLayerInfo
        value={{
          board,
          people: [],
          me: 'Анна',
          linkOf: (id) => `https://example.com/?comment=${id}`,
        }}
      >
        <iframe
          ref={(el) => {
            if (el) {
              Object.defineProperty(el, 'contentWindow', {
                value: { postMessage },
                configurable: true,
              });
              Object.defineProperty(el, 'offsetWidth', { value: 1920, configurable: true });
            }
            frameRef.current = el;
          }}
          title="slide"
        />
        <CommentsLayer frame={frameRef} origin="https://slot.example" />
      </CommentsLayerInfo>
    </SiteCommentsContext>
  );
};

beforeEach(() => {
  globalThis.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver;
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe('a new comment in CommentsLayer', () => {
  it('stays with the page it was started on, its words too', async () => {
    const add = vi.fn<ISiteComments['add']>(async () => null);
    const on = (board: string) => (
      <Harness threads={[]} postMessage={vi.fn()} board={board} add={add} placing />
    );
    const { rerender } = render(on('A.dc.html'));
    const frame = document.querySelector('iframe')!;
    const pick = (selector: string) =>
      act(() => {
        window.dispatchEvent(
          new MessageEvent('message', {
            origin: 'https://slot.example',
            source: frame.contentWindow,
            data: {
              type: 'tk:picked',
              selector,
              tag: 'h1',
              text: 'Title',
              rect: { x: 0, y: 40, width: 960, height: 20 },
            },
          }),
        );
      });
    const field = () => document.querySelector<HTMLTextAreaElement>('.hx-cm-draft textarea');
    pick('main > h1');
    fireEvent.change(field()!, { target: { value: 'hello' } });

    rerender(on('B.dc.html'));
    expect(field()).toBeNull();
    pick('main > h2');
    expect(field()?.value).toBe('');

    rerender(on('A.dc.html'));
    expect(field()?.value).toBe('hello');
    await act(async () => {
      fireEvent.click(document.querySelector('.hx-cm-draft__send')!);
    });
    expect(add).toHaveBeenCalledTimes(1);
    expect(add).toHaveBeenCalledWith(
      expect.objectContaining({ board: 'A.dc.html', block: 'main > h1', text: 'hello', x: 50, y: 40 }),
    );
  });
});

describe('guest comments in CommentsLayer', () => {
  it('tracks guest component selector via tk:anchors, outlines the block, and shows component label in card', () => {
    const postMessage = vi.fn();
    render(<Harness threads={[guestThread]} postMessage={postMessage} />);

    expect(commentAnchors([guestThread])).toEqual([
      { key: 'cm-g-7', pick: null, selector: 'section.hero > h1.title' },
    ]);
    expect(postMessage).toHaveBeenCalledWith(
      { type: 'tk:anchors', items: [{ key: 'cm-g-7', pick: null, selector: 'section.hero > h1.title' }] },
      'https://slot.example',
    );

    const frame = document.querySelector('iframe')!;
    // Slide announcing readiness re-syncs anchors so warm/newly loaded slides always report component boxes.
    postMessage.mockClear();
    act(() => {
      window.dispatchEvent(
        new MessageEvent('message', {
          origin: 'https://slot.example',
          source: frame.contentWindow,
          data: { type: 'tk:deck-ready', w: 1920, h: 1080, steps: 0 },
        }),
      );
    });
    expect(postMessage).toHaveBeenCalledWith(
      { type: 'tk:anchors', items: [{ key: 'cm-g-7', pick: null, selector: 'section.hero > h1.title' }] },
      'https://slot.example',
    );

    // Slide reports the live bounding box of the guest's picked component.
    act(() => {
      window.dispatchEvent(
        new MessageEvent('message', {
          origin: 'https://slot.example',
          source: frame.contentWindow,
          data: {
            type: 'tk:anchored',
            vw: 1920,
            vh: 1080,
            items: [{ key: 'cm-g-7', box: [100, 120, 400, 60], shown: [100, 120, 400, 60], covered: false }],
          },
        }),
      );
    });

    const pin = document.querySelector<HTMLButtonElement>('.hx-cm-pin');
    expect(pin).not.toBeNull();
    expect(document.querySelector('.hx-cm-block')).toBeNull();

    // Hovering the pin outlines the exact component.
    fireEvent.pointerEnter(pin!);
    expect(document.querySelector('.hx-cm-block')).not.toBeNull();
    fireEvent.pointerLeave(pin!);
    expect(document.querySelector('.hx-cm-block')).toBeNull();

    // Clicking the pin opens the card with the component label and hides team reply/react inputs.
    fireEvent.click(pin!);
    expect(document.querySelector('.hx-cm-block')).not.toBeNull();
    expect(document.querySelector('.hx-cm-blk')?.textContent).toContain('Главный заголовок');
    expect(document.querySelector('.hx-cm-reply')).toBeNull();
    expect(document.querySelector('.hx-cm-msg__tools')).toBeNull();
  });

  it('parses anchor selector/tag/rect in fetchGuestComments and strips legacy body selector', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: true,
        status: 200,
        json: async () => [
          {
            id: 1,
            board: 'slides/01.html',
            x: 0.5,
            y: 0.5,
            text: 'Новый',
            name: 'Гость',
            at: '2026-12-04T10:00:00Z',
            anchor: {
              selector: 'div.card > h2',
              tag: 'h2',
              label: 'Заголовок',
              rect: { x: 10, y: 20, width: 300, height: 40 },
            },
          },
          {
            id: 2,
            board: 'slides/01.html',
            x: 0.2,
            y: 0.3,
            text: 'Старый',
            name: 'Гость',
            at: '2026-12-03T10:00:00Z',
            anchor: {
              selector: 'body',
              tag: 'div',
              label: 'Старый блок',
              rect: { x: 384, y: 324, width: 0, height: 0 },
            },
          },
        ],
      }),
    );
    const list = await fetchGuestComments('proj-1');
    expect(list).toHaveLength(2);
    expect(list?.[0]).toMatchObject({
      selector: 'div.card > h2',
      tag: 'h2',
      label: 'Заголовок',
      rect: { x: 10, y: 20, width: 300, height: 40 },
    });
    expect(list?.[1]).toMatchObject({
      selector: '',
      label: 'Старый блок',
      rect: { x: 384, y: 324, width: 0, height: 0 },
    });
  });
});
