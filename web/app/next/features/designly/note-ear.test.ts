// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest';
import { createEar, heardBy, notesHeard } from '@/next/features/designly/note-ear';
import { t } from '@/next/i18n';

describe('a note attached while the voice is written down', () => {
  it('gets its words later, and its list is told', () => {
    const ear = createEar('Bigger');
    const heard = vi.fn();
    ear.bind(heard);
    ear.write('Bigger and bolder');
    expect(heard).toHaveBeenCalledTimes(1);
    expect(heardBy([{ text: 'Bigger', ear }, { text: 'other' }], ear).map((n) => n.text)).toEqual([
      'Bigger and bolder',
      'other',
    ]);
    ear.end(false);
    expect(ear.busy).toBe(false);
    ear.write('late');
    expect(ear.text).toBe('Bigger and bolder');
  });

  it('holds a message until the words are there', async () => {
    const ear = createEar('');
    const note = { text: '', ear };
    const ready = notesHeard([note, { text: 'typed' }]);
    ear.write('Make it red');
    ear.end(false);
    await expect(ready).resolves.toEqual([{ text: 'Make it red', ear }, { text: 'typed' }]);
    expect(notesHeard([note])).toBeNull();
  });

  it('says that the voice was not recognized', async () => {
    const ear = createEar('');
    const ready = notesHeard([{ text: '', ear }]);
    ear.end(true);
    expect((await ready)?.[0].text).toBe(t('next.notes.unheard'));
  });
});
