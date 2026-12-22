import { describe, expect, it } from 'vitest';
import { join, keepPlace, place, placeAgain, spanOf, unheard } from '@/next/features/composer/dictated-text';

describe('the place of the words', () => {
  it('puts them at the caret and knows where they are', () => {
    expect(place('Открой', ' файл и', 'закрой его')).toBe('Открой файл и закрой его');
    expect(spanOf('Открой ', 'файл')).toEqual({ from: 7, to: 11 });
    expect(spanOf('', ' look at ')).toEqual({ from: 0, to: 7 });
    expect(spanOf('typed', ' ')).toBeNull();
    expect(join('a ', ' b ')).toBe('a b');
  });
});

describe('what is new after the part the person took over', () => {
  it('is the rest of a text that goes on', () => {
    expect(unheard('look at the logs', 'look at')).toBe(' the logs');
    expect(unheard('look', '')).toBe('look');
  });

  it('is found after the taken words when they are heard again with other signs and capitals', () => {
    expect(unheard('Привет, это живая диктовка и ещё.', 'Привет. Это живая.')).toBe('диктовка и ещё.');
    expect(unheard('So we open the file, then close it.', 'So. We open. The file.')).toBe('then close it.');
  });

  it('neither loses nor repeats a word when the taken part got a word more or less', () => {
    expect(unheard('Ну вот открой мне файл настроек', 'Вот открой мне файл.')).toBe('настроек');
    expect(unheard('Открой файл настроек и закрой', 'Открой этот вот файл настроек')).toBe('и закрой');
  });

  it('skips as many words as were taken when none of them is there', () => {
    expect(unheard('one two three', 'раз два')).toBe('three');
    expect(unheard('one', 'раз два')).toBe('');
    // the beginning of another word is not the taken one
    expect(unheard('Приветствую всех', 'Привет')).toBe('всех');
  });
});

describe('a recording recognized after its dictation broke off', () => {
  const heard = { shown: 'Привет. Это', taken: '' };

  it('takes the place of the words heard then, and leaves what was typed around them', () => {
    expect(placeAgain('До. Привет. Это после', 'Привет, это живая диктовка.', heard)).toBe(
      'До. Привет, это живая диктовка. после',
    );
  });

  it('adds only the rest where the person changed or sent them', () => {
    expect(placeAgain('Привет всем', 'Привет, это живая диктовка.', heard)).toBe(
      'Привет всем живая диктовка.',
    );
    expect(placeAgain('', 'Привет, это живая диктовка.', heard)).toBe('живая диктовка.');
    expect(placeAgain('', 'Привет, это.', heard)).toBe('');
  });

  it('does not take a part of another word for the words heard then', () => {
    const one = { shown: 'он', taken: '' };
    expect(placeAgain('звонок он балкон', 'он пришёл', one)).toBe('звонок он пришёл балкон');
    expect(placeAgain('балкон', 'он пришёл', one)).toBe('балкон пришёл');
  });

  it('goes to the end where nothing was heard', () => {
    expect(placeAgain('typed', 'said', undefined)).toBe('typed said');
    expect(placeAgain('typed', 'said', { shown: '', taken: '' })).toBe('typed said');
  });
});

describe('the caret the person put somewhere', () => {
  it('stays with its text while words come before, after or around it', () => {
    // after the words that come: it moves with the text it is in
    expect(keepPlace('a hello z', 'a hello there z', 9)).toBe(15);
    // before them: it stays
    expect(keepPlace('a hello z', 'a hello there z', 1)).toBe(1);
    // the same text: nothing moves
    expect(keepPlace('a b', 'a b', 2)).toBe(2);
    // in a word that was taken back: it does not leave the words
    expect(keepPlace('a hello z', 'a hi z', 6)).toBe(4);
  });
});
