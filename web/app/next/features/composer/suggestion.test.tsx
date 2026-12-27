// @vitest-environment jsdom
import { useState } from 'react';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import Composer, { type IComposerProps } from '@/next/features/composer/composer';
import { saveRecent } from '@/next/features/composer/prompts';
import { pinLocale } from '@/next/i18n';

let coarse = false;
let n = 0;

beforeEach(() => {
  pinLocale('en');
  coarse = false;
  n += 1;
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
  window.matchMedia = ((query: string) => ({
    matches: coarse && query.includes('coarse'),
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  })) as unknown as typeof window.matchMedia;
});
afterEach(cleanup);

const HINT = 'run the tests of the form';

const base = (over: Partial<IComposerProps> = {}): IComposerProps => ({
  value: '',
  onChange: vi.fn(),
  onSubmit: vi.fn(),
  mode: 'idle',
  onStop: () => Promise.resolve(),
  picker: null,
  attachments: [],
  onFiles: vi.fn(),
  onRemoveAttachment: vi.fn(),
  onRetryAttachment: vi.fn(),
  recording: null,
  onCancelRecording: vi.fn(),
  onFinishRecording: vi.fn(),
  maxText: 1000,
  ...over,
});

/** The field as its host keeps it: the text, and the hint until it is taken or put away. */
const Host = ({ over = {}, onSubmit }: { over?: Partial<IComposerProps>; onSubmit?: () => void }) => {
  const [value, setValue] = useState(over.value ?? '');
  const [done, setDone] = useState(false);
  const suggestion = done ? null : { key: `turn-${n}`, text: HINT, onDone: () => setDone(true) };
  return (
    <Composer
      {...base({ suggestion, ...over, onSubmit: onSubmit ?? vi.fn() })}
      value={value}
      onChange={setValue}
    />
  );
};

const field = () => screen.getByRole('textbox') as HTMLTextAreaElement;
const shown = () => document.querySelector('.hx-composer__next');

describe('the hint of the next message', () => {
  it('stands in the empty field, and Tab takes it there and sends nothing', () => {
    const onSubmit = vi.fn();
    render(<Host onSubmit={onSubmit} />);
    expect(shown()?.textContent).toBe(`${HINT}Tab`);
    field().focus();
    expect(fireEvent.keyDown(field(), { key: 'Tab' })).toBe(false);
    expect(field().value).toBe(HINT);
    expect(field().selectionStart).toBe(HINT.length);
    expect(document.activeElement).toBe(field());
    expect(shown()).toBeNull();
    expect(onSubmit).not.toHaveBeenCalled();
    // The next Tab moves the focus on, as ever.
    expect(fireEvent.keyDown(field(), { key: 'Tab' })).toBe(true);
  });

  it('shows and accepts all lines of a long hint without adding its source or sending it', () => {
    const text = 'Check the failing browser scenario.\n' + 'LongIdentifier'.repeat(20);
    const onSubmit = vi.fn();
    const onDone = vi.fn();
    render(
      <Host onSubmit={onSubmit} over={{ suggestion: { key: 'long', text, source: 'Model', onDone } }} />,
    );
    expect(shown()?.querySelector('.hx-composer__nexttext')?.textContent).toBe(text);
    expect(field().value).toBe('');
    fireEvent.keyDown(field(), { key: 'Tab' });
    expect(field().value).toBe(text);
    expect(onDone).toHaveBeenCalledOnce();
    expect(onSubmit).not.toHaveBeenCalled();
    expect(shown()).toBeNull();
  });

  it('leaves Tab alone with a modifier, inside an IME composition and with no hint', () => {
    const { unmount } = render(<Host />);
    expect(fireEvent.keyDown(field(), { key: 'Tab', shiftKey: true })).toBe(true);
    expect(fireEvent.keyDown(field(), { key: 'Tab', isComposing: true })).toBe(true);
    expect(field().value).toBe('');
    unmount();
    render(<Host over={{ suggestion: null }} />);
    expect(fireEvent.keyDown(field(), { key: 'Tab' })).toBe(true);
    expect(fireEvent.keyDown(field(), { key: 'Escape' })).toBe(true);
  });

  it('is put away permanently by Esc, but typing hides it only while the field is non-empty', () => {
    const { unmount } = render(<Host />);
    expect(fireEvent.keyDown(field(), { key: 'Escape' })).toBe(false);
    expect(shown()).toBeNull();
    expect(field().value).toBe('');
    unmount();
    render(<Host />);
    fireEvent.change(field(), { target: { value: 'o' } });
    expect(shown()).toBeNull();
    fireEvent.change(field(), { target: { value: '' } });
    expect(shown()?.textContent).toBe(`${HINT}Tab`);
  });

  it('shows in a new empty chat, and does not show while the agent is working', () => {
    const { rerender } = render(<Host over={{ mode: 'new' }} />);
    expect(shown()?.textContent).toBe(`${HINT}Tab`);
    rerender(<Host over={{ mode: 'working' }} />);
    expect(shown()).toBeNull();
  });

  it.each<[string, Partial<IComposerProps>]>([
    ['the agent is working', { mode: 'working' }],
    ['the agent asks', { mode: 'answer' }],
    ['there is a draft', { value: 'mine' }],
    [
      'a file is attached',
      { attachments: [{ id: 'f', name: 'a.txt', kind: 'file', status: 'error', error: 'no' }] },
    ],
    ['a quote is picked', { quotes: [{ id: 'q', label: 'words', remark: false }] }],
    ['a dictation goes on', { recording: { startedAt: 1, busy: false, level: null } }],
    ['the field cannot be used', { quiet: true }],
  ])('does not show when %s', (_, over) => {
    render(<Host over={over} />);
    expect(shown()).toBeNull();
  });

  it('gives way to the list of earlier messages, whose Tab takes a row of the list', () => {
    saveRecent(['an earlier message']);
    render(<Host />);
    expect(shown()).not.toBeNull();
    fireEvent.keyDown(field(), { key: 'ArrowUp' });
    expect(document.querySelector('.hx-ph')).not.toBeNull();
    expect(shown()).toBeNull();
    fireEvent.keyDown(field(), { key: 'Tab' });
    expect(field().value).toBe('an earlier message');
  });

  it('is taken by a tap on a touch screen', () => {
    coarse = true;
    render(<Host />);
    fireEvent.click(screen.getByRole('button', { name: `Put the hint in the field: ${HINT}` }));
    expect(field().value).toBe(HINT);
    expect(document.activeElement).toBe(field());
  });

  it('is told to a screen reader once', () => {
    const view = render(<Host />);
    const status = () => screen.getByRole('status').textContent;
    expect(status()).toBe(`Hint for the next message: ${HINT}. Tab puts it in the field`);
    expect(shown()?.getAttribute('aria-hidden')).toBe('true');
    // A title of the field's own would be read again at every focus.
    expect(field().title).not.toContain(HINT);
    view.unmount();
    render(<Host />);
    expect(shown()).not.toBeNull();
    expect(status()).toBe('');
  });
});
