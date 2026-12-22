// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import QuestionCard, { type TCardSend } from '@/next/features/questions/question-card';
import type { AnswerItem, Question } from '@/next/features/questions/types';
import { toast } from '@/next/ui/toast';

vi.mock('@/next/ui/toast', () => ({ toast: vi.fn() }));

beforeEach(() => {
  vi.useFakeTimers();
  vi.mocked(toast).mockClear();
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

const question: Question = {
  id: 'q1',
  turnId: 't1',
  askedAt: 0,
  state: { k: 'open' },
  items: [
    {
      header: 'Layout',
      question: 'How to show the steps?',
      multi: false,
      options: [
        { label: 'Step by step', description: null, preview: null },
        { label: 'One screen', description: null, preview: null },
      ],
    },
    {
      header: 'Refusal',
      question: 'What to show on a refusal?',
      multi: true,
      options: [
        { label: 'Bank reason', description: null, preview: null },
        { label: 'Other card', description: null, preview: null },
      ],
    },
  ],
};

const activePane = () => document.querySelector('.hx-ask__pane[data-active="true"] .hx-ask__q')?.textContent;

describe('QuestionCard', () => {
  it('moves on after a single choice, takes a digit key, and keeps the choices when sending fails', async () => {
    let reject!: (error: Error) => void;
    const onAnswer = vi.fn(() => new Promise((_, fail) => (reject = fail)));
    render(<QuestionCard question={question} device="d1" ownAnswer="" onAnswer={onAnswer} />);
    expect(activePane()).toBe('How to show the steps?');

    fireEvent.click(screen.getByText('Step by step'));
    act(() => void vi.advanceTimersByTime(260));
    expect(activePane()).toBe('What to show on a refusal?');

    fireEvent.keyDown(document.body, { key: '2' });
    fireEvent.click(screen.getByText('Send answers'));
    expect(onAnswer).toHaveBeenCalledWith('q1', [
      { i: 0, choices: [0] },
      { i: 1, choices: [1] },
    ]);
    expect(document.querySelector('.hx-ask')?.getAttribute('data-sending')).toBe('true');

    await act(async () => reject(new Error('down')));
    expect(screen.getByText('The answer did not reach the agent')).toBeTruthy();
    expect(screen.getByText('Other card').closest('button')?.getAttribute('aria-pressed')).toBe('true');
  });

  it('leaves with a closing phase once the question is answered', () => {
    const { rerender } = render(
      <QuestionCard question={question} device="d1" ownAnswer="" onAnswer={vi.fn()} />,
    );
    rerender(
      <QuestionCard
        question={{ ...question, state: { k: 'answered', at: 1, byDevice: 'd1' } }}
        device="d1"
        ownAnswer=""
        onAnswer={vi.fn()}
      />,
    );
    expect(document.querySelector('.hx-ask')?.getAttribute('data-state')).toBe('closing');
    act(() => void vi.advanceTimersByTime(260));
    expect(document.querySelector('.hx-ask')).toBeNull();
  });
});

// the card folded for an answer in the chat. Enter in the field does what the card's button does.
describe('Enter in the field', () => {
  const one: Question = { ...question, items: [question.items[0]] };

  it('sends the own answer of the last step', () => {
    const onAnswer = vi.fn(() => Promise.resolve());
    let send: (() => TCardSend) | null = null;
    render(
      <QuestionCard
        question={one}
        device="d1"
        ownAnswer="My own words"
        onAnswer={onAnswer}
        onSendReady={(next) => {
          send = next;
        }}
      />,
    );
    let sent: TCardSend = 'none';
    act(() => {
      sent = send?.() ?? 'none';
    });
    expect(sent).toBe('answered');
    expect(onAnswer).toHaveBeenCalledWith('q1', [{ i: 0, choices: [], text: 'My own words' }]);
  });

  it('sends nothing without an answer', () => {
    const onAnswer = vi.fn(() => Promise.resolve());
    let send: (() => TCardSend) | null = null;
    render(
      <QuestionCard
        question={one}
        device="d1"
        ownAnswer=""
        onAnswer={onAnswer}
        onSendReady={(next) => {
          send = next;
        }}
      />,
    );
    let sent: TCardSend = 'answered';
    act(() => {
      sent = send?.() ?? 'none';
    });
    expect(sent).toBe('none');
    expect(onAnswer).not.toHaveBeenCalled();
  });
});

// own words on a card of several questions used to move from step to step with «Дальше» and the last press
// did nothing, for good. Words that cannot finish the card go to the chat as a message.
describe('own words on a card of several questions', () => {
  it('leaves them to the chat from Enter, without answering the card', () => {
    const onAnswer = vi.fn(() => Promise.resolve());
    let send: (() => TCardSend) | null = null;
    render(
      <QuestionCard
        question={question}
        device="d1"
        ownAnswer="Too hard, let us talk"
        onAnswer={onAnswer}
        onSendReady={(next) => {
          send = next;
        }}
      />,
    );
    let sent: TCardSend = 'none';
    act(() => {
      sent = send?.() ?? 'none';
    });
    expect(sent).toBe('chat');
    expect(onAnswer).not.toHaveBeenCalled();
    expect(activePane()).toBe('How to show the steps?');
  });

  it('sends them to the chat from the card button', () => {
    const onAnswer = vi.fn(() => Promise.resolve());
    const onWrite = vi.fn();
    render(
      <QuestionCard
        question={question}
        device="d1"
        ownAnswer="Too hard, let us talk"
        onAnswer={onAnswer}
        onWrite={onWrite}
      />,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Send to chat' }));
    expect(onWrite).toHaveBeenCalledTimes(1);
    expect(onAnswer).not.toHaveBeenCalled();
  });
});

describe('how the question ended without this page', () => {
  const card = (state: Question['state']) => (
    <QuestionCard question={{ ...question, state }} device="d1" ownAnswer="" onAnswer={vi.fn()} />
  );

  it.each([
    [{ k: 'answered', at: 1, byDevice: 'd2' }, 'You answered on another device'],
    [{ k: 'closed', reason: 'answered-in-terminal' }, 'The question was answered in the terminal'],
    [
      { k: 'closed', reason: 'expired' },
      'The question timed out: the agent went on without an answer. Write to it if your answer still matters',
    ],
  ] as [Question['state'], string][])('says it once: %o', (state, words) => {
    const { rerender } = render(card({ k: 'open' }));
    rerender(card(state));
    rerender(card(state));
    expect(vi.mocked(toast).mock.calls).toEqual([[words]]);
    expect(document.querySelector('.hx-ask')?.getAttribute('data-state')).toBe('closing');
  });

  it('says nothing of this page’s own answer', () => {
    const { rerender } = render(card({ k: 'open' }));
    rerender(card({ k: 'answered', at: 1, byDevice: 'd1' }));
    expect(toast).not.toHaveBeenCalled();
  });
});

describe('an answer the agent did not take', () => {
  it('offers to send it again, and the terminal where the dialog is not the one on the card', async () => {
    const onAnswer = vi.fn((_id: string, _answers: AnswerItem[]) => Promise.resolve());
    const terminal = vi.fn();
    const one: Question = { ...question, items: [question.items[0]] };
    const card = (state: Question['state']) => (
      <QuestionCard
        question={{ ...one, state }}
        device="d1"
        ownAnswer=""
        onAnswer={onAnswer}
        onOpenTerminal={terminal}
      />
    );
    const { rerender } = render(card({ k: 'open' }));
    fireEvent.click(screen.getByText('One screen'));
    fireEvent.click(screen.getByText('Send answers'));
    await act(async () => {});
    rerender(card({ k: 'answering', opId: 'o1' }));
    rerender(card({ k: 'open' }));
    expect(screen.getByText('The answer did not reach the agent')).toBeTruthy();
    fireEvent.click(screen.getByText('Retry'));
    expect(onAnswer.mock.calls).toEqual([
      ['q1', [{ i: 0, choices: [1] }]],
      ['q1', [{ i: 0, choices: [1] }]],
    ]);
    rerender(card({ k: 'open', refused: 'menu-unmatched' }));
    expect(screen.getByText('The terminal shows something else now. Answer there')).toBeTruthy();
    fireEvent.click(screen.getByText('Open the terminal'));
    expect(terminal).toHaveBeenCalledTimes(1);
  });

  it('does not offer to repeat an answer of another device', () => {
    const card = (state: Question['state']) => (
      <QuestionCard question={{ ...question, state }} device="d1" ownAnswer="" onAnswer={vi.fn()} />
    );
    const { rerender } = render(card({ k: 'open' }));
    rerender(card({ k: 'answering', opId: 'o1' }));
    rerender(card({ k: 'open' }));
    expect(screen.queryByText('The answer did not reach the agent')).toBeNull();
    expect(screen.queryByText('Retry')).toBeNull();
  });
});

describe('several questions', () => {
  const words: Question = {
    ...question,
    items: [{ header: 'Name', question: 'What to call it?', multi: false, options: [] }, question.items[0]],
  };

  it('keeps the words of a question without options and goes on', () => {
    const onAnswer = vi.fn((_id: string, _answers: AnswerItem[]) => Promise.resolve());
    const onTaken = vi.fn();
    const card = (own: string) => (
      <QuestionCard question={words} device="d1" ownAnswer={own} onAnswer={onAnswer} onTaken={onTaken} />
    );
    const { rerender } = render(card('Harbour'));
    fireEvent.click(screen.getByText('Next'));
    expect(onTaken).toHaveBeenCalledTimes(1);
    rerender(card(''));
    expect(activePane()).toBe('How to show the steps?');
    fireEvent.click(screen.getByText('One screen'));
    fireEvent.click(screen.getByText('Send answers'));
    expect(onAnswer).toHaveBeenCalledWith('q1', [
      { i: 0, choices: [], text: 'Harbour' },
      { i: 1, choices: [1] },
    ]);
  });

  it('sends the choice made last, not the one before it', () => {
    const onAnswer = vi.fn((_id: string, _answers: AnswerItem[]) => Promise.resolve());
    render(<QuestionCard question={question} device="d1" ownAnswer="" onAnswer={onAnswer} />);
    fireEvent.click(screen.getByText('Step by step'));
    act(() => void vi.advanceTimersByTime(260));
    fireEvent.click(screen.getByText('Other card'));
    fireEvent.click(screen.getByText('Layout'));
    fireEvent.click(screen.getByText('One screen'));
    act(() => void vi.advanceTimersByTime(260));
    expect(onAnswer).toHaveBeenCalledWith('q1', [
      { i: 0, choices: [1] },
      { i: 1, choices: [1] },
    ]);
  });
});
