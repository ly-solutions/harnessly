// @vitest-environment jsdom
import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { t } from '@/next/i18n';
import StudioBar from '@/next/features/designly/studio-bar';
import { SiteChat } from '@/next/features/designly/site-chat';

describe('StudioBar', () => {
  it('renders the shared mockup bar chrome with compact mode switch, address pill, and right actions', () => {
    const onClick = vi.fn();
    render(
      <StudioBar
        className="hx-scene3d__bar"
        mode={{ state: 'Редактирование', editing: true, action: { onClick, ask: false } }}
        address={{ title: 'Сцена', subtitle: 'черновик: cycles' }}
        right={<button type="button">Share</button>}
      />,
    );

    const bar = screen.getByRole('banner');
    expect(bar.className).toContain('hx-browser__bar');
    expect(bar.className).toContain('hx-studio-bar');
    expect(bar.className).toContain('hx-scene3d__bar');
    expect(screen.getByText('Сцена')).toBeTruthy();
    expect(screen.getByText('черновик: cycles')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Share' })).toBeTruthy();
  });
});

describe('SiteChat title dropdown', () => {
  it('opens the chat menu from the title chevron and triggers new chat (null) or switching chats', () => {
    const onPick = vi.fn();
    render(
      <SiteChat
        title="Текущий чат"
        chats={{
          currentId: 'c1',
          list: [
            { id: 'c1', title: 'Текущий чат' },
            { id: 'c2', title: 'Второй чат' },
          ],
          onPick,
        }}
        mode="chat"
        float={null}
        onFloat={() => undefined}
        dock="left"
        width={340}
        onWidth={() => undefined}
        onZone={() => undefined}
        onHide={() => undefined}
        onMode={() => undefined}
        more={[]}
        onOpenSite={() => undefined}
      >
        <div />
      </SiteChat>,
    );

    const trigger = screen.getByRole('button', { name: /Текущий чат/ });
    fireEvent.click(trigger);

    const newChat = screen.getByRole('menuitem', { name: t('next.assistant.newChat') });
    fireEvent.click(newChat);
    expect(onPick).toHaveBeenCalledWith(null);

    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Второй чат' }));
    expect(onPick).toHaveBeenCalledWith('c2');
  });
});
