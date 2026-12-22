// @vitest-environment jsdom
import { cleanup, fireEvent, render } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { readDeckMessage } from './bridge';
import DeckStrip from './deck-strip';
import { DeckPager } from './deck-subs';
import type { IDeckBoard } from './deck-view';

afterEach(cleanup);

describe('deck steps & transitions', () => {
  it('reads transition and step count from tk:deck-ready', () => {
    expect(
      readDeckMessage({ type: 'tk:deck-ready', w: 1920, h: 1080, steps: 2, transition: 'slide' }),
    ).toEqual({ k: 'ready', w: 1920, h: 1080, steps: 2, transition: 'slide' });
    expect(
      readDeckMessage({ type: 'tk:deck-ready', w: 1920, h: 1080, steps: 2, transition: 'invalid' }),
    ).toEqual({ k: 'ready', w: 1920, h: 1080, steps: 2 });
  });

  it('expands slide step folder in DeckStrip and selects individual steps', () => {
    Element.prototype.scrollIntoView = vi.fn();
    const boards: IDeckBoard[] = [
      { path: 'slides/01.html', title: 'Выручка' },
      { path: 'slides/02.html', title: 'Итоги' },
    ];
    const onGo = vi.fn();
    const onGoStep = vi.fn();
    const { getByLabelText, getByText, queryByText } = render(
      <DeckStrip
        boards={boards}
        index={0}
        onGo={onGo}
        activeStep={null}
        stepsOf={(path) =>
          path === 'slides/01.html'
            ? [
                { n: 1, label: 'Выручка', motion: 'fade', count: 2 },
                { n: 2, label: 'Аудитория', motion: 'rise', count: 1 },
              ]
            : undefined
        }
        transitionOf={(path) => (path === 'slides/01.html' ? 'slide' : undefined)}
        onGoStep={onGoStep}
        thumb={() => null}
        making={() => false}
        pending={0}
      />,
    );

    expect(queryByText('База')).toBeNull();
    fireEvent.click(getByLabelText('Раскрыть шаги слайда'));

    expect(getByText('База')).toBeTruthy();
    expect(getByText('Выручка')).toBeTruthy();
    expect(getByText('Аудитория')).toBeTruthy();

    fireEvent.click(getByText('Выручка'));
    expect(onGoStep).toHaveBeenCalledWith(0, 1);

    fireEvent.click(getByText('База'));
    expect(onGoStep).toHaveBeenCalledWith(0, 0);

    fireEvent.click(getByText('Финал'));
    expect(onGoStep).toHaveBeenCalledWith(0, null);
  });

  it('keeps pager next enabled when steps remain on the last slide and toggles edit step preview', () => {
    const onPrev = vi.fn();
    const onNext = vi.fn();
    const onChange = vi.fn();
    const { getByLabelText, getByText } = render(
      <DeckPager
        n={2}
        total={2}
        canPrev={true}
        canNext={true}
        onPrev={onPrev}
        onNext={onNext}
        step={{ current: null, total: 2, editable: true, onChange }}
      />,
    );

    const nextBtn = getByLabelText('Next slide') as HTMLButtonElement;
    expect(nextBtn.disabled).toBe(false);
    fireEvent.click(nextBtn);
    expect(onNext).toHaveBeenCalledTimes(1);

    fireEvent.click(getByText('Шаги · 2'));
    expect(onChange).toHaveBeenCalledWith(0);
  });
});
