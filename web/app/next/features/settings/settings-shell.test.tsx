// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import SettingsShell from '@/next/features/settings/settings-shell';
import { pinLocale } from '@/next/i18n';

beforeAll(() => {
  pinLocale('ru');
  Element.prototype.scrollTo = () => undefined;
});
afterEach(cleanup);

describe('the head of Settings', () => {
  it('is the title alone without a way out: no menu button before it, on a wide window or a phone', () => {
    for (const pageOpen of [true, false]) {
      render(
        <SettingsShell section="models" pageOpen={pageOpen} lead="" onPick={vi.fn()} onBack={vi.fn()}>
          <p>page</p>
        </SettingsShell>,
      );
      const head = document.querySelector('.hx-set__nav-head');
      expect(head?.textContent).toBe('Настройки');
      expect(head?.querySelector('button, svg')).toBeNull();
      expect(screen.queryByRole('button', { name: /меню|menu/i })).toBeNull();
      cleanup();
    }
  });

  it('has a way out to the chats before the title when the screen gives one', () => {
    const onLeave = vi.fn();
    render(
      <SettingsShell
        section="models"
        pageOpen={false}
        lead=""
        onPick={vi.fn()}
        onBack={vi.fn()}
        onLeave={onLeave}
      >
        <p>page</p>
      </SettingsShell>,
    );
    const head = document.querySelector('.hx-set__nav-head');
    const leave = within(head as HTMLElement).getByRole('button', { name: 'Чаты' });
    expect(head?.firstElementChild).toBe(leave);
    expect(head?.textContent).toBe('Настройки');
    fireEvent.click(leave);
    expect(onLeave).toHaveBeenCalledTimes(1);
  });

  it('keeps the way back from a section to the list apart from the way out', () => {
    const onBack = vi.fn();
    const onLeave = vi.fn();
    render(
      <SettingsShell section="hosts" pageOpen lead="" onPick={vi.fn()} onBack={onBack} onLeave={onLeave}>
        <p>page</p>
      </SettingsShell>,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Все настройки' }));
    expect(onBack).toHaveBeenCalledTimes(1);
    expect(onLeave).not.toHaveBeenCalled();
  });
});

describe('Settings in a tab', () => {
  const modelKids = [{ id: 'claude', section: 'claude', label: 'Claude Code' }] as const;
  const hostKids = [{ id: 'host-a', section: 'hosts', item: 'a', label: 'Machine A' }] as const;

  it('opens the default Models page from the phone list and keeps disclosure separate from navigation', () => {
    const onPick = vi.fn();
    const { container } = render(
      <SettingsShell
        section="models"
        pageOpen={false}
        onPick={onPick}
        onBack={vi.fn()}
        modelKids={modelKids}
        hostKids={hostKids}
      >
        <p>page</p>
      </SettingsShell>,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Модели' }));
    expect(onPick).toHaveBeenCalledWith('models');
    const toggle = screen.getByRole('button', { name: /Свернуть список.*Модели/ });
    fireEvent.click(toggle);
    expect(toggle.getAttribute('aria-expanded')).toBe('false');
    expect(container.querySelector('#hx-set-kids-models')?.hasAttribute('inert')).toBe(true);
    fireEvent.click(toggle);
    expect(toggle.getAttribute('aria-expanded')).toBe('true');
    expect(container.querySelector('#hx-set-kids-models')?.hasAttribute('inert')).toBe(false);
    fireEvent.click(screen.getByRole('button', { name: 'Claude Code' }));
    fireEvent.click(screen.getByRole('button', { name: /Развернуть список.*Виртуальные машины/ }));
    fireEvent.click(screen.getByRole('button', { name: 'Machine A' }));
    expect(onPick.mock.calls).toEqual([['models'], ['claude', undefined], ['hosts', 'a']]);
  });

  it('only exposes the visible phone screen and backs out of it before opening the chat drawer', () => {
    vi.stubGlobal('matchMedia', (media: string) => ({
      matches: true,
      media,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    }));
    try {
      const onLeave = vi.fn();
      const onBack = vi.fn();
      const shell = (pageOpen: boolean) => (
        <SettingsShell
          section="models"
          pageOpen={pageOpen}
          modelKids={modelKids}
          onLeave={onLeave}
          onBack={onBack}
          onPick={vi.fn()}
        >
          <p>page</p>
        </SettingsShell>
      );
      const { container, rerender } = render(shell(false));
      const nav = container.querySelector('.hx-set__nav');
      const page = container.querySelector('.hx-set__page');
      expect(nav?.hasAttribute('inert')).toBe(false);
      expect(page?.hasAttribute('inert')).toBe(true);
      rerender(shell(true));
      expect(nav?.hasAttribute('inert')).toBe(true);
      expect(page?.hasAttribute('inert')).toBe(false);
      fireEvent.keyDown(window, { key: 'Escape' });
      expect(onBack).toHaveBeenCalledOnce();
      expect(onLeave).not.toHaveBeenCalled();
      rerender(shell(false));
      fireEvent.keyDown(window, { key: 'Escape' });
      expect(onLeave).toHaveBeenCalledOnce();
    } finally {
      vi.unstubAllGlobals();
    }
  });
});
