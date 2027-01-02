// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import { ChatLinks, type IContextBlock } from '@/next/features/chat/handoff';
import { ContextCard } from '@/next/features/chat/handoff-card';
import { pinLocale } from '@/next/i18n';

beforeAll(() => pinLocale('en'));
afterEach(cleanup);

const block = (over: Partial<IContextBlock>): IContextBlock => ({
  kind: 'handoff',
  fromId: 'tab-a1',
  title: 'Contract',
  agent: 'claude',
  model: 'claude-opus-5-5',
  mode: 'note',
  text: 'the text it carries',
  ...over,
});

describe('the card of a context that came along', () => {
  it('shows the text of a note and opens the chat it came from', () => {
    const open = vi.fn();
    render(
      <ChatLinks.Provider value={{ has: () => true, open }}>
        <ContextCard block={block({})} />
      </ChatLinks.Provider>,
    );
    expect(screen.getByText('the text it carries')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Open chat' }));
    expect(open).toHaveBeenCalledWith('tab-a1');
  });

  it('shows no path or id where the new agent reads the chat itself', () => {
    render(
      <ChatLinks.Provider value={{ has: () => true, open: vi.fn() }}>
        <ContextCard block={block({ mode: 'link', text: 'Previous conversation: tab-a1' })} />
      </ChatLinks.Provider>,
    );
    expect(screen.getByText('Link to the chat · Claude · claude-opus-5-5')).toBeTruthy();
    expect(screen.queryByText(/Previous conversation/)).toBeNull();
    expect(screen.getByRole('button', { name: 'Open chat' })).toBeTruthy();
  });

  it('says of a change of agent in place whom the chat was taken over from, and links nowhere', () => {
    render(
      <ChatLinks.Provider value={{ has: () => true, open: vi.fn() }}>
        <ContextCard
          block={block({ kind: 'switch', mode: 'history', text: 'Private context file: /data/v2/x.jsonl' })}
        />
      </ChatLinks.Provider>,
    );
    expect(screen.getByText('Chat taken over from Claude')).toBeTruthy();
    expect(screen.getByText('Full context · claude-opus-5-5')).toBeTruthy();
    expect(screen.queryByText(/x\.jsonl/)).toBeNull();
    expect(screen.queryByRole('button')).toBeNull();
  });
});
