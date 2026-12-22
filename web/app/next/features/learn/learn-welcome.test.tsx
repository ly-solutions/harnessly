// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { createRef } from 'react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { pinLocale, t } from '@/next/i18n';
import { PortalContext } from '@/next/ui/portal';
import LearnWelcome from './learn-welcome';

beforeAll(() => pinLocale('ru'));
beforeEach(() => {
  vi.useFakeTimers();
  window.localStorage.clear();
  window.history.replaceState(null, '', '/agents/');
});
afterEach(() => {
  cleanup();
  document.body.replaceChildren();
  vi.useRealTimers();
});

const host = createRef<HTMLDivElement>();
const show = () =>
  render(
    <PortalContext.Provider value={host}>
      <div className="hx-root" ref={host} />
      <LearnWelcome fresh />
    </PortalContext.Provider>,
  );
/** Long enough for the card to come or to leave: its exit starts only after the render that closes it. */
const settle = () => {
  act(() => void vi.advanceTimersByTime(2500));
  act(() => void vi.advanceTimersByTime(500));
};
const card = () => screen.queryByText(t('next.learn.welcome.title'));

/** Something on the page, as `html` draws it; answers with the way to take it off. */
const put = (html: string) => {
  const box = document.createElement('div');
  box.innerHTML = html;
  document.body.append(box);
  return () => box.remove();
};

describe('LearnWelcome', () => {
  it('comes on a first launch, and any answer puts it away for good', () => {
    const first = show();
    expect(card()).toBeNull();
    settle();
    expect(card()).toBeTruthy();
    // The card is a dialog itself: it does not give way to itself.
    settle();
    expect(card()).toBeTruthy();
    fireEvent.click(screen.getByLabelText(t('next.learn.close')));
    settle();
    expect(card()).toBeNull();
    first.unmount();
    show();
    settle();
    expect(card()).toBeNull();
  });

  it.each([
    ['«Что нового»', '<section class="hx-news"></section>'],
    ['the model’s picker', '<div class="hx-picker" role="dialog"></div>'],
    ['a menu', '<div role="menu"></div>'],
    ['the field’s commands', '<div class="hx-composer"><div role="listbox"></div></div>'],
  ])('waits for %s, and steps aside when it opens later', (_, html) => {
    const close = put(html);
    show();
    settle();
    expect(card()).toBeNull();
    close();
    settle();
    expect(card()).toBeTruthy();

    const again = put(html);
    settle();
    expect(card()).toBeNull();
    again();
    settle();
    expect(card()).toBeTruthy();
  });

  it.each([
    ['a list that is a part of the page', '<div role="listbox"></div>'],
    ['a closed card the page keeps', '<div role="dialog" inert></div>'],
  ])('does not wait for %s', (_, html) => {
    put(html);
    show();
    settle();
    expect(card()).toBeTruthy();
  });
});
