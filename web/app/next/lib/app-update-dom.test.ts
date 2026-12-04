// @vitest-environment jsdom
import { afterEach, expect, it } from 'vitest';
import { documentBlocksReload } from '@/next/lib/app-update';

afterEach(() => document.body.replaceChildren());

it('holds a new build while someone is writing in the active composer', () => {
  const editor = document.createElement('textarea');
  document.body.append(editor);
  editor.focus();
  editor.value = 'Draft';
  expect(documentBlocksReload(document)).toBe(true);
  editor.blur();
  expect(documentBlocksReload(document)).toBe(false);
});

it('holds the reload for a modal or a pending local upload', () => {
  document.body.innerHTML = '<div role="dialog" aria-modal="true"></div>';
  expect(documentBlocksReload(document)).toBe(true);
  document.body.innerHTML = '<span class="hx-attach" data-status="uploading"></span>';
  expect(documentBlocksReload(document)).toBe(true);
  document.body.firstElementChild?.setAttribute('data-status', 'ready');
  expect(documentBlocksReload(document)).toBe(false);
});
