import { expect, it } from 'vitest';
import { askBoard, takeNoteBoard } from './open-note';

it('keeps pending board navigation in the chat that asked, even for the same project', () => {
  askBoard({ design: 'demo', board: 'First', chat: 'tab-a' });
  expect(takeNoteBoard('demo', 'tab-b')).toBeNull();
  expect(takeNoteBoard('demo')).toBeNull();
  askBoard({ design: 'demo', board: 'Second', chat: 'tab-b' });
  expect(takeNoteBoard('demo', 'tab-a')).toBe('First');
  expect(takeNoteBoard('demo', 'tab-b')).toBe('Second');
  expect(takeNoteBoard('demo', 'tab-b')).toBeNull();
});

it('keeps only the latest requested board for a returning chat', () => {
  askBoard({ design: 'shop', board: 'Cart', chat: 'tab-a' });
  askBoard({ design: 'shop', board: 'Payment', chat: 'tab-a' });
  expect(takeNoteBoard('shop', 'tab-a')).toBe('Payment');
  expect(takeNoteBoard('shop', 'tab-a')).toBeNull();
});
