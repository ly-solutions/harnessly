import { expect, it } from 'vitest';
import { ALIVE, ALIVE_TRIES, AliveWatch, readAlive } from './frame-alive';

it('reads what the board says of itself', () => {
  expect(readAlive({ type: 'tk:alive', blank: false })).toBe(ALIVE.ok);
  expect(readAlive({ type: 'tk:alive', blank: true })).toBe(ALIVE.blank);
  expect(readAlive({ type: 'tk:alive' })).toBeNull();
  expect(readAlive(null)).toBeNull();
});

it('opens a board anew after two misses in a row', () => {
  const watch = new AliveWatch();
  watch.alive();
  expect(watch.miss(ALIVE.silent)).toBe(false);
  watch.alive();
  expect(watch.miss(ALIVE.silent)).toBe(false);
  watch.rest();
  expect(watch.miss(ALIVE.silent)).toBe(false);
  expect(watch.miss(ALIVE.blank)).toBe(true);
});

it('leaves alone a board that never answered and one that is blank by itself', () => {
  const old = new AliveWatch();
  for (let i = 0; i < 10; i += 1) expect(old.miss(ALIVE.silent)).toBe(false);
  const blank = new AliveWatch();
  let opened = 0;
  for (let i = 0; i < 40; i += 1) if (blank.miss(ALIVE.blank)) opened += 1;
  expect(opened).toBe(ALIVE_TRIES);
});
