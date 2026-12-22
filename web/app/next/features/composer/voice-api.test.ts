import { describe, expect, it } from 'vitest';
import { readVoiceRefusal } from './voice-api';

describe('readVoiceRefusal', () => {
  it('keeps the words the machine gave beside the code', () => {
    expect(
      readVoiceRefusal({ r: 'refused', code: 'internal', message: 'Для этой модели не сохранён ключ' }),
    ).toEqual({
      code: 'internal',
      message: 'Для этой модели не сохранён ключ',
      reason: null,
    });
  });

  it('reads why the ChatGPT plan did not recognize, and leaves out a reason it does not know', () => {
    const refusal = { r: 'refused', code: 'conflict', message: 'x' };
    expect(readVoiceRefusal({ ...refusal, reason: 'no-login' }).reason).toBe('no-login');
    expect(readVoiceRefusal({ ...refusal, reason: 'a-later-one' })).toEqual({
      code: 'conflict',
      message: 'x',
      reason: null,
    });
  });

  it('reads a refusal without words as an empty message, so the page says its own', () => {
    expect(readVoiceRefusal({ r: 'refused', code: 'internal' })).toEqual({
      code: 'internal',
      message: '',
      reason: null,
    });
  });

  it('refuses an answer that is no refusal', () => {
    expect(() => readVoiceRefusal(null)).toThrow();
    expect(() => readVoiceRefusal({ r: 'refused', code: 'nonsense' })).toThrow();
  });
});
