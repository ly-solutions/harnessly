import { describe, expect, it } from 'vitest';
import { enterIsNewline, isTypedSpace, KEY_ACTION, keyAction } from '@/next/features/composer/keys';

const key = (over: Partial<Parameters<typeof keyAction>[0]> = {}) => ({
  key: 'Enter',
  shiftKey: false,
  ctrlKey: false,
  metaKey: false,
  altKey: false,
  isComposing: false,
  ...over,
});

describe('isTypedSpace', () => {
  it.each<[string, string, boolean]>([
    [' ', 'insertText', true],
    ['\u00a0', 'insertText', true],
    [' ', 'insertCompositionText', true],
    [' ', 'insertReplacementText', true],
    ['. ', 'insertText', true],
    ['  ', 'insertText', true],
    [' word', 'insertText', false],
    ['. word', 'insertText', false],
    ['.', 'insertText', false],
    ['\n', 'insertLineBreak', false],
    [' ', 'insertFromPaste', false],
    [' ', 'insertFromDrop', false],
    [' ', 'insertDictationResult', false],
  ])('%j by %s: %s', (text, inputType, space) => {
    expect(isTypedSpace(text, inputType)).toBe(space);
  });
});

describe('keyAction', () => {
  it('sends right away on Enter and Ctrl/Cmd+Enter, after the turn on Alt/⌥+Enter, a new line on Shift+Enter', () => {
    expect(keyAction(key(), false)).toBe(KEY_ACTION.send);
    expect(keyAction(key({ ctrlKey: true }), false)).toBe(KEY_ACTION.send);
    expect(keyAction(key({ metaKey: true }), false)).toBe(KEY_ACTION.send);
    expect(keyAction(key({ altKey: true }), false)).toBe(KEY_ACTION.queue);
    expect(keyAction(key({ altKey: true, shiftKey: true }), false)).toBeNull();
    expect(keyAction(key({ shiftKey: true }), false)).toBe(KEY_ACTION.newline);
  });

  it('leaves Enter to a touch keyboard and to an IME, and other keys to the field', () => {
    expect(keyAction(key(), true)).toBe(KEY_ACTION.newline);
    expect(keyAction(key({ isComposing: true }), false)).toBeNull();
    expect(keyAction(key({ isComposing: true }), false, false)).toBeNull();
    expect(keyAction(key({ key: 'a' }), false)).toBeNull();
  });

  it('makes Enter a new line when Enter does not send, and keeps Ctrl/Cmd+Enter sending', () => {
    expect(keyAction(key(), false, false)).toBe(KEY_ACTION.newline);
    expect(keyAction(key({ shiftKey: true }), false, false)).toBe(KEY_ACTION.newline);
    expect(keyAction(key({ ctrlKey: true }), false, false)).toBe(KEY_ACTION.send);
    expect(keyAction(key({ metaKey: true }), false, false)).toBe(KEY_ACTION.send);
    expect(keyAction(key({ altKey: true }), false, false)).toBe(KEY_ACTION.queue);
    expect(keyAction(key({ key: 'a' }), false, false)).toBeNull();
  });
});

describe('enterIsNewline', () => {
  const android =
    'Mozilla/5.0 (Linux; Android 16; Pixel 9) AppleWebKit/537.36 Chrome/158.0.0.0 Mobile Safari/537.36';
  const windows =
    'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/158.0.0.0 Safari/537.36';
  it('is so on a phone', () => expect(enterIsNewline(true, android)).toBe(true));
  it('is not on a Windows laptop that reports only its touch screen', () =>
    expect(enterIsNewline(true, windows)).toBe(false));
  it('is not where there is a mouse', () => expect(enterIsNewline(false, android)).toBe(false));
});
