// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, it, expect, vi } from 'vitest';
import { t } from '@/next/i18n';
import LoaderGuide from './loader-guide';
import SiteLoader, { SiteLoadError } from './site-loader';
import { LOAD_STAGE } from './site-load';

beforeEach(() => {
  vi.useFakeTimers();
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});
const wait = () =>
  act(() => {
    vi.advanceTimersByTime(60000);
  });
const words = (s: string) => t('next.site.guide.' + s);
const button = (name: string) => screen.getByRole('button', { name: words(name) });
// jsdom lacks AnimationEvent, so React subscribes to the prefixed event.
const finishAnimation = (el: Element) => fireEvent(el, new Event('webkitAnimationEnd', { bubbles: true }));
const caption = (key: string) => screen.getByText(words(key));

it('shows the full guide during creation and advances with the progress animation', () => {
  render(<SiteLoader stage={LOAD_STAGE.opening} onboarding />);
  expect(screen.queryByText(/^(Авто|Пауза|Play automatically|Pause)$/)).toBeNull();
  wait();
  expect(caption('editor.step1')).toBeTruthy();
  expect(screen.queryByRole('button', { name: /^(Дальше|Назад|Next|Back)$/ })).toBeNull();
  finishAnimation(document.querySelector('.hx-guide__nav i')!);
  expect(caption('editor.step2')).toBeTruthy();
});

it('shows only the animated agents, loading status and rotating tips on ordinary loads', () => {
  const { container } = render(<SiteLoader stage={LOAD_STAGE.opening} />);
  expect(container.querySelector('.hx-guide')).toBeNull();
  expect(container.querySelectorAll('.hx-site-load__pointer')).toHaveLength(2);
  expect(screen.queryByRole('button')).toBeNull();
  expect(screen.getByText(t('next.site.loadTip.settings'))).toBeTruthy();
  act(() => {
    vi.advanceTimersByTime(4000);
  });
  expect(screen.getByText(t('next.site.loadPages'))).toBeTruthy();
  expect(screen.getByText(t('next.site.loadTip.settings'))).toBeTruthy();
  act(() => {
    vi.advanceTimersByTime(4000);
  });
  expect(screen.getByText(t('next.site.loadTip.settings'))).toBeTruthy();
  act(() => {
    vi.advanceTimersByTime(4000);
  });
  expect(screen.getByText(t('next.site.loadTip.share'))).toBeTruthy();
});

it('supports direct topics, keyboard and swipes without extra step controls', () => {
  render(<LoaderGuide />);
  fireEvent.click(button('contents'));
  fireEvent.click(caption('states.title'));
  expect(caption('states.step1')).toBeTruthy();
  fireEvent.click(button('frame'));
  expect(caption('states.step2')).toBeTruthy();
  fireEvent.keyDown(button('frame'), { key: 'ArrowLeft' });
  expect(caption('states.step1')).toBeTruthy();
  const stage = button('frame');
  fireEvent.touchStart(stage, { touches: [{ clientX: 240, clientY: 100 }] });
  fireEvent.touchEnd(stage, { changedTouches: [{ clientX: 40, clientY: 102 }] });
  expect(caption('states.step2')).toBeTruthy();
  fireEvent.click(button('contents'));
  fireEvent.keyDown(button('close'), { key: 'Escape' });
  expect(caption('states.step2')).toBeTruthy();
});

it('walks every step, verifying both arrow wings meet a point on the matching outline', () => {
  const { container } = render(<LoaderGuide />);
  const tips = new Set();
  for (let i = 0; i < 51; i++) {
    const label = container.querySelector('p')!.textContent;
    expect(label).not.toContain('next.site.');
    tips.add(label);
    const img = screen.getByRole('img');
    expect(img.getAttribute('src')).toContain('.webp');
    fireEvent.load(img);
    if (container.querySelector('.hx-guide__flight')) {
      const rates = container.querySelectorAll('.hx-guide__rates button');
      expect(rates[0].getAttribute('aria-pressed')).toBe('true');
      finishAnimation(container.querySelector('.hx-guide__flight g')!);
      expect(rates[1].getAttribute('aria-pressed')).toBe('true');
      fireEvent.click(rates[0]);
      expect(rates[0].getAttribute('aria-pressed')).toBe('true');
      fireEvent.keyDown(rates[0], { key: 'ArrowRight' });
      continue;
    }
    if (container.querySelector('.hx-guide__sketch[data-result=true]')) {
      expect(container.querySelector('.hx-guide__stem')).toBeNull();
      fireEvent.click(button('frame'));
      continue;
    }
    const path = (sel: string) => container.querySelector(sel)!.getAttribute('d')!;
    const end = path('.hx-guide__stem').split(' ').slice(-2).join(' ');
    expect(end).not.toContain('NaN');
    expect(path('.hx-guide__ink > path')).toContain(end);
    expect(path('.hx-guide__headstroke').split('M' + end)).toHaveLength(3);
    fireEvent.click(button('frame'));
  }
  expect(tips.size).toBe(51);
  expect(caption('editor.step1')).toBeTruthy();
  fireEvent.keyDown(button('frame'), { key: 'ArrowLeft' });
  expect(caption('save.step3')).toBeTruthy();
});

it('starts in editing and shows the result of sending a request before manual editing', () => {
  render(<LoaderGuide />);
  const picture = () => screen.getByRole('img').getAttribute('src');
  expect(picture()).toContain('editor.webp');
  fireEvent.load(screen.getByRole('img'));
  wait();
  expect(caption('editor.step1')).toBeTruthy();
  fireEvent.click(button('frame'));
  expect(picture()).toContain('ask.webp');
  fireEvent.click(button('frame'));
  expect(picture()).toContain('wide.webp');
  fireEvent.click(button('frame'));
  expect(caption('word.step1')).toBeTruthy();
  fireEvent.keyDown(button('frame'), { key: 'ArrowLeft' });
  expect(caption('editor.step3')).toBeTruthy();
});

it('swipes through the pick, prompt and attach independently and cancels typing on rewind', () => {
  const { container } = render(<LoaderGuide />);
  fireEvent.click(button('note.title'));
  const swipe = (dx: number) => {
    const stage = button('frame');
    fireEvent.touchStart(stage, { touches: [{ clientX: 160, clientY: 120 }] });
    fireEvent.touchEnd(stage, { changedTouches: [{ clientX: 160 + dx, clientY: 123 }] });
    fireEvent.load(screen.getByRole('img'));
  };
  swipe(-70);
  expect(container.querySelectorAll('[data-hover]')).toHaveLength(5);
  swipe(-70);
  expect(container.querySelector('.hx-guide__caret')).toBeTruthy();
  swipe(70);
  wait();
  expect(caption('note.step2')).toBeTruthy();
  expect(container.querySelector('.hx-guide__caret')).toBeNull();
  swipe(-70);
  swipe(-70);
  expect(caption('note.step4')).toBeTruthy();
  expect(container.querySelector('.hx-guide__selected')).toBeTruthy();
});

it('shows manual text replacement before the annotation lesson', () => {
  const { container } = render(<LoaderGuide />);
  fireEvent.click(button('word.title'));
  for (const name of ['editor', 'selection', 'word', 'done']) {
    const image = screen.getByRole('img');
    expect(image.getAttribute('src')).toContain(name + '.webp');
    fireEvent.load(image);
    expect(container.querySelector('.hx-guide__response')).toBeNull();
    if (name === 'selection') expect(container.querySelector('.hx-guide__typing')).toBeTruthy();
    fireEvent.click(button('frame'));
  }
  expect(caption('note.step1')).toBeTruthy();
});

it('drops device menu highlights while swiping and swaps each bitmap with its own ink', () => {
  const { container } = render(<LoaderGuide />);
  fireEvent.click(button('device.title'));
  for (const name of ['site', 'device', 'models', 'iphone', 'site', 'device', 'overview']) {
    const image = screen.getByRole('img');
    expect(image.getAttribute('src')).toContain(name + '.webp');
    expect(container.querySelector('.hx-guide__ink')).toBeNull();
    fireEvent.load(image);
    expect(container.querySelectorAll('.hx-guide__plane > img')).toHaveLength(1);
    expect(container.querySelector('.hx-guide__tap')).toBeNull();
    expect(container.querySelectorAll('.hx-guide__loop')).toHaveLength(
      ['iphone', 'overview'].includes(name) ? 0 : 1,
    );
    fireEvent.click(button('frame'));
  }
});

it('consumes horizontal panning without blocking vertical scrolling or pinch zoom', () => {
  render(<LoaderGuide />);
  const stage = button('frame');
  fireEvent.touchStart(stage, { touches: [{ clientX: 45, clientY: 100 }] });
  expect(fireEvent.touchMove(stage, { cancelable: true, touches: [{ clientX: 115, clientY: 110 }] })).toBe(
    false,
  );
  expect(fireEvent.touchMove(stage, { cancelable: true, touches: [{ clientX: 46, clientY: 190 }] })).toBe(
    true,
  );
  expect(fireEvent.wheel(stage, { cancelable: true, deltaX: 10, deltaY: 1 })).toBe(false);
  expect(fireEvent.wheel(stage, { cancelable: true, deltaX: 10, ctrlKey: true })).toBe(true);
  expect(fireEvent.wheel(stage, { cancelable: true, deltaY: 35 })).toBe(true);
});

it('keeps the selected step on manual pause and resumes on request', () => {
  const { container } = render(<LoaderGuide />);
  const guide = container.querySelector('.hx-guide')!;
  fireEvent.click(button('pause'));
  wait();
  expect(guide.getAttribute('data-frozen')).toBe('true');
  fireEvent.click(button('frame'));
  expect(guide.getAttribute('data-paused')).toBe('true');
  expect(caption('editor.step2')).toBeTruthy();
  fireEvent.click(button('resume'));
  expect(guide.getAttribute('data-paused')).toBe('false');
});

it('shows how to invite people, open link access and check guest rights before copying', () => {
  const { container } = render(<LoaderGuide />);
  fireEvent.click(button('share.title'));
  for (const picture of ['resource', 'invite', 'restricted', 'audience', 'rights', 'public']) {
    fireEvent.click(button('frame'));
    const image = screen.getByRole('img');
    expect(image.getAttribute('src')).toContain(picture + '.webp');
    fireEvent.load(image);
    expect(container.querySelector('.hx-guide__share rect')).toBeTruthy();
  }
  expect(caption('share.step7')).toBeTruthy();
});

it('only reports a failed prototype when asked and hides chat if unavailable', () => {
  const onRetry = vi.fn(),
    onReport = vi.fn();
  const props = { title: 'Failed', reason: 'No response', onRetry };
  const { rerender } = render(<SiteLoadError {...props} onReport={onReport} />);
  fireEvent.click(screen.getByRole('button', { name: t('next.load.retry') }));
  expect(onRetry).toHaveBeenCalledOnce();
  expect(onReport).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', { name: t('next.site.dev.sendToChat') }));
  expect(onReport).toHaveBeenCalledOnce();
  rerender(<SiteLoadError {...props} />);
  expect(screen.getAllByRole('button')).toHaveLength(1);
});

it('keeps the loading surface through retry, with details hidden until requested', () => {
  const failure = {
    title: 'Could not open',
    reason: 'Broken code',
    details: 'TypeError at Cart:20',
    onRetry: vi.fn(),
  };
  const { container, rerender } = render(<SiteLoader stage={LOAD_STAGE.opening} failure={failure} />);
  const surface = container.querySelector('.hx-site-load');
  expect(screen.queryByText(failure.details)).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: t('next.site.loadIssue.more') }));
  expect(screen.getByText(failure.details)).toBeTruthy();
  rerender(<SiteLoader stage={LOAD_STAGE.opening} />);
  expect(container.querySelector('.hx-site-load')).toBe(surface);
  expect(screen.queryByRole('alert')).toBeNull();
  expect(container.querySelector('[data-closing=true]')).toBeTruthy();
  act(() => {
    vi.advanceTimersByTime(450);
  });
  expect(container.querySelector('.hx-site-load__failure')).toBeNull();
});

it('offers a manual fallback only if the automatic report fails', () => {
  const props = { title: 'Error', reason: 'Reason', details: 'Stack', onReport: vi.fn() };
  const { rerender } = render(<SiteLoadError {...props} repair="sending" />);
  const send = () => screen.queryByRole('button', { name: t('next.site.dev.sendToChat') });
  expect(send()).toBeNull();
  expect(screen.queryByText(t('next.site.loadIssue.working'))).toBeNull();
  rerender(<SiteLoadError {...props} repair="working" />);
  expect(send()).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: t('next.site.loadIssue.more') }));
  expect(screen.getByText('Stack')).toBeTruthy();
  rerender(<SiteLoadError {...props} repair="undelivered" />);
  expect(props.onReport).not.toHaveBeenCalled();
  fireEvent.click(send()!);
  expect(props.onReport).toHaveBeenCalledOnce();
});

it('resumes at the same step, wraps after the final step and ignores retired steps', () => {
  const storageKey = 'guide-test';
  const start = () => render(<LoaderGuide storageKey={storageKey} />);
  localStorage.setItem(storageKey, 'removed');
  const first = start();
  expect(caption('editor.step1')).toBeTruthy();
  finishAnimation(document.querySelector('.hx-guide__nav i')!);
  first.unmount();
  const again = start();
  expect(caption('editor.step2')).toBeTruthy();
  again.unmount();
  localStorage.setItem(storageKey, 'save/formats');
  start();
  expect(caption('save.step3')).toBeTruthy();
  finishAnimation(document.querySelector('.hx-guide__nav [aria-current] i')!);
  expect(caption('editor.step1')).toBeTruthy();
  localStorage.removeItem(storageKey);
});
