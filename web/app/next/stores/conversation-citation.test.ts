import { afterEach, expect, it } from 'vitest';
import { applyEntryUpdate, applyStep, entryStore, key } from '@/next/stores/conversation';

const conv = 'tab-citation';
const reply = { t: 'say', id: 'a', turnId: null, at: 1, rev: 1 } as const;
const answer = 'Готово. [Видео](https://example.com).';
const entries =
  '<citation_entries>\nMEMORY.md:1-2|note=[context]\n</citation_entries>\n<rollout_ids>abc</rollout_ids>';
const footer = '<oai-mem-citation>\n' + entries + '\n</oai-mem-citation>';
afterEach(() => entryStore.delete(key(conv, reply.id)));

it('keeps only the visible reply through streaming updates and transcript replay', () => {
  applyStep(conv, { ...reply, md: answer }, null);
  for (const [i, suffix] of [
    '<oai-mem-citation>',
    footer.slice(0, 60),
    footer.slice(0, -4),
    footer,
    entries,
  ].entries()) {
    const entry = { ...reply, rev: i + 2, md: answer + '\n' + suffix };
    applyEntryUpdate(conv, entry);
    expect(entryStore.get(key(conv, reply.id))).toEqual({ ...entry, md: answer });
  }
});

it.each([
  '```xml\n' + footer + '\n```',
  '`' + footer + '`',
  footer + '\nОписание',
  '<citation_entries>example</citation_entries>',
])('preserves example %#', (md) => {
  applyStep(conv, { ...reply, md }, null);
  expect(entryStore.get(key(conv, reply.id))).toMatchObject({ md });
});
