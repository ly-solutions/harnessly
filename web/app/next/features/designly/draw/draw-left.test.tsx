// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useRef } from 'react';
import DrawLayer from '@/next/features/designly/draw/draw-layer';
import { useDrawTool } from '@/next/features/designly/draw/use-draw-tool';
import { PICK_TOOL } from '@/next/features/designly/draw/types';
import { AreaCardContext, type INoteArea } from '@/next/features/designly/note-area';
import { addSiteComment } from '@/next/features/designly/panel/api';
import { captureDrawing } from '@/next/features/designly/draw/send';
import { pinLocale, t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';

vi.mock('@/next/features/designly/draw/send', () => ({
  captureDrawing: vi.fn(async () => ({ text: 'sent' })),
}));
vi.mock('@/next/features/designly/panel/api', () => ({ addSiteComment: vi.fn(async () => undefined) }));

pinLocale('ru');
const card = vi.fn<(area: INoteArea) => void>();

/** The board's view cut to what the drawing needs: the strip over the page, the frame and the layer. */
const View = () => {
  const frame = useRef<HTMLIFrameElement>(null);
  const tool = useDrawTool({
    conv: 'tab-a',
    machine: 'local' as MachineId,
    artifact: 'a',
    board: 'b.html',
    device: 'phone',
    zoom: 100,
    pickOn: false,
    togglePick: () => undefined,
  });
  return (
    <AreaCardContext value={card}>
      <button type="button" onClick={() => tool.choose(PICK_TOOL.draw)}>
        draw
      </button>
      <button type="button" onClick={() => tool.choose(PICK_TOOL.area)}>
        area
      </button>
      {tool.palette}
      <iframe ref={frame} title="page" />
      {tool.layerShown && <DrawLayer frame={frame} origin="*" {...tool.layerProps} />}
    </AreaCardContext>
  );
};

const layer = () => document.querySelector<HTMLElement>('.hx-draw-layer');
const press = (name: string) => act(async () => screen.getByRole('button', { name }).click());
const drag = (from: [number, number], to: [number, number]) => {
  const at = ([clientX, clientY]: [number, number]) => ({ clientX, clientY, button: 0, pointerId: 1 });
  fireEvent.pointerDown(layer()!, at(from));
  fireEvent.pointerMove(layer()!, at(to));
  fireEvent.pointerUp(layer()!, at(to));
};
const wait = () => act(async () => void (await vi.advanceTimersByTimeAsync(2000)));
const clear = () => screen.queryByRole('button', { name: t('next.site.draw.leftClear') });

beforeEach(() => {
  vi.useFakeTimers();
  HTMLElement.prototype.setPointerCapture = () => undefined;
});
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  vi.useRealTimers();
  window.localStorage.clear();
});

describe('marks left over the board', () => {
  it('are named after Esc, and one press removes strokes and dots, touching neither comments nor the agent', async () => {
    render(<View />);
    await press('draw');
    drag([10, 10], [60, 60]);
    drag([90, 90], [90, 90]);
    expect(clear()).toBeNull(); // the palette has its own bin
    act(() => void fireEvent.keyDown(window, { key: 'Escape' }));
    await wait();
    expect(card).toHaveBeenCalledTimes(1); // the card opened; the person closes it without sending
    expect(layer()).not.toBeNull();
    expect(screen.getByRole('group', { name: t('next.site.draw.left') })).toBeTruthy();
    await press(t('next.site.draw.leftClear'));
    expect(layer()).toBeNull();
    expect(clear()).toBeNull();
    expect(captureDrawing).not.toHaveBeenCalled();
    expect(addSiteComment).not.toHaveBeenCalled();
  });

  it('go with the frame of an area pulled beside them', async () => {
    render(<View />);
    await press('draw');
    drag([10, 10], [60, 60]);
    await press('area');
    drag([20, 20], [120, 120]);
    await wait();
    expect(document.querySelector('.hx-draw-area')).not.toBeNull();
    await press(t('next.site.draw.leftClear'));
    expect(layer()).toBeNull();
  });

  it('are gone by themselves once the drawing is sent', async () => {
    render(<View />);
    await press('draw');
    drag([10, 10], [60, 60]);
    await press(t('next.site.draw.done'));
    await wait();
    expect(clear()).not.toBeNull();
    await act(async () => void (await card.mock.calls[0][0].message({ url: 'http://x', port: 1 })));
    expect(captureDrawing).toHaveBeenCalledTimes(1);
    expect(vi.mocked(captureDrawing).mock.calls[0][0].shapes).toHaveLength(1);
    expect(layer()).toBeNull();
    expect(clear()).toBeNull();
  });
});
