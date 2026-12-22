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
/** What a keyboard puts into the empty field, as the browser tells it; false: the page kept it out. */
const type = (data: string, inputType = 'insertText', cancelable = true) => {
  const said = { data, inputType, bubbles: true };
  if (!fireEvent(field(), new InputEvent('beforeinput', { ...said, cancelable }))) return false;
  // The prototype's setter, as the browser: React learns of the text by the event.
  Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set?.call(
    field(),
    field().value + data,
  );
  fireEvent(field(), new InputEvent('input', said));
  return true;
};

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

  it.each<[string, boolean]>([
    ['a computer', false],
    ['a phone', true],
  ])('is taken by a space on %s, which does not stay, and sends nothing', (_, phone) => {
    coarse = phone;
    const onSubmit = vi.fn();
    render(<Host onSubmit={onSubmit} />);
    field().focus();
    expect(type(' ')).toBe(false);
    expect(field().value).toBe(HINT);
    expect(field().selectionStart).toBe(HINT.length);
    expect(document.activeElement).toBe(field());
    expect(shown()).toBeNull();
    expect(onSubmit).not.toHaveBeenCalled();
    // The next space is a space.
    expect(type(' ')).toBe(true);
    expect(field().value).toBe(`${HINT} `);
  });

  it.each([' ', '\u00a0'])('is taken by a space an IME composes and cannot be stopped (%j)', (space) => {
    coarse = true;
    render(<Host />);
    field().focus();
    type(space, 'insertCompositionText', false);
    expect(field().value).toBe(HINT);
    // The IME commits the space it was composing: it does not stay either.
    type(space);
    expect(field().value).toBe(HINT);
    type('!');
    expect(field().value).toBe(`${HINT}!`);
  });

  it.each<[string, string]>([
    [' pasted', 'insertFromPaste'],
    [' ', 'insertFromPaste'],
    [' said aloud', 'insertDictationResult'],
    [' said aloud', 'insertText'],
  ])('is not taken by the text %j of %s', (text, inputType) => {
    render(<Host />);
    type(text, inputType);
    expect(field().value).toBe(text);
    expect(shown()).toBeNull();
  });

  it('leaves the space alone with no hint', () => {
    render(<Host over={{ suggestion: null }} />);
    expect(type(' ')).toBe(true);
    expect(field().value).toBe(' ');
  });

  it('says on a phone that a space takes it, also one with a stylus', () => {
    coarse = true;
    render(<Host />);
    expect(shown()?.querySelector('kbd')?.textContent).toBe('space');
    expect(shown()?.tagName).toBe('BUTTON');
    cleanup();
    // The stylus is a fine pointer beside the finger: such a phone is not «touch only».
    const { matchMedia } = window;
    window.matchMedia = ((query: string) => ({
      ...matchMedia(query),
      matches: query === '(pointer: coarse)',
    })) as unknown as typeof window.matchMedia;
    render(<Host />);
    expect(shown()?.querySelector('kbd')?.textContent).toBe('space');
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

  it('is put away by Esc and by typing, and does not come back', () => {
    const { unmount } = render(<Host />);
    expect(fireEvent.keyDown(field(), { key: 'Escape' })).toBe(false);
    expect(shown()).toBeNull();
    expect(field().value).toBe('');
    unmount();
    render(<Host />);
    fireEvent.change(field(), { target: { value: 'o' } });
    expect(shown()).toBeNull();
    fireEvent.change(field(), { target: { value: '' } });
    expect(shown()).toBeNull();
  });

  it.each<[string, Partial<IComposerProps>]>([
    ['the agent works', { mode: 'working' }],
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
    expect(status()).toBe(`Hint for the next message: ${HINT}. Tab or a space puts it in the field`);
    expect(shown()?.getAttribute('aria-hidden')).toBe('true');
    // A title of the field's own would be read again at every focus.
    expect(field().title).not.toContain(HINT);
    view.unmount();
    render(<Host />);
    expect(shown()).not.toBeNull();
    expect(status()).toBe('');
  });
});
