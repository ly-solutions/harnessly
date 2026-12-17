// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import SettingsShell from '@/next/features/settings/settings-shell';
import { pinLocale } from '@/next/i18n';
import { leaveTour, startTour } from '@/next/stores/tour';

beforeEach(() => {
  vi.useFakeTimers();
  pinLocale('ru');
  localStorage.clear();
  Element.prototype.scrollTo = () => undefined;
});
afterEach(() => {
  cleanup();
  leaveTour();
  vi.useRealTimers();
});

const settle = () =>
  act(async () => {
    await vi.advanceTimersByTimeAsync(1000);
  });

const mount = (pageOpen = false) => {
  const onLearn = vi.fn();
  const onLeave = vi.fn();
  const onPick = vi.fn();
  render(
    <SettingsShell
      section={pageOpen ? 'claude' : 'models'}
      pageOpen={pageOpen}
      onLearn={onLearn}
      onLeave={onLeave}
      onPick={onPick}
      onBack={vi.fn()}
      island={
        <div className="hx-isle">
          <div className="hx-fold" />
        </div>
      }
    >
      <p>Page</p>
    </SettingsShell>,
  );
  return { onLearn, onLeave, onPick };
};

const start = () => fireEvent.click(screen.getByRole('button', { name: 'Как тут всё устроено' }));
const dialog = () => screen.getByRole('dialog');
const press = (name: string) => fireEvent.click(within(dialog()).getByRole('button', { name }));

describe('the settings tour', () => {
  it('only offers a tour on the first root visit, with manual replay after dismissal', async () => {
    mount(true);
    await settle();
    expect(screen.queryByRole('dialog')).toBeNull();
    cleanup();
    mount();
    await settle();
    expect(dialog().textContent).toContain('Настройки стали проще');
    press('Не сейчас');
    await settle();
    expect(screen.queryByRole('dialog')).toBeNull();
    cleanup();
    mount();
    await settle();
    expect(screen.queryByRole('dialog')).toBeNull();
    start();
    press('Показать');
    press('Пропустить');
    await settle();
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('leaves the existing hands-on lesson alone', async () => {
    startTour('safe');
    mount();
    await settle();
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('uses the real settings menu and offers Learn only after all five tips', async () => {
    const { onLearn, onPick, onLeave } = mount(true);
    start();
    press('Показать');
    for (const [i, step] of ['models', 'connections', 'env', 'hosts', 'assistant'].entries()) {
      expect(dialog().dataset.step).toBe(step);
      expect(dialog().textContent).toContain(`${i + 1} из 5`);
      if (step === 'connections') {
        expect(dialog().textContent).toContain('Подключения — к чему у агента есть доступ');
        expect(dialog().textContent).toContain('GitLab');
        expect(dialog().textContent).not.toContain('GitHub');
      }
      press(step === 'assistant' ? 'Готово' : 'Дальше');
    }
    expect(dialog().textContent).toContain('Посмотреть другие уроки?');
    expect(onLearn).not.toHaveBeenCalled();
    press('Все уроки');
    await settle();
    expect(onLearn).toHaveBeenCalledOnce();
    expect(onPick).not.toHaveBeenCalled();
    expect(onLeave).not.toHaveBeenCalled();
  });

  it('supports arrow keys and Escape without navigating away', async () => {
    const { onLeave } = mount(true);
    start();
    fireEvent.keyDown(dialog(), { key: 'ArrowRight' });
    expect(dialog().dataset.step).toBe('models');
    fireEvent.keyDown(dialog(), { key: 'ArrowLeft' });
    expect(dialog().dataset.step).toBe('intro');
    fireEvent.keyDown(dialog(), { key: 'Escape' });
    await settle();
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(onLeave).not.toHaveBeenCalled();
  });
});
