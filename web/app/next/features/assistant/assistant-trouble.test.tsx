// @vitest-environment jsdom
// What the screen says when the machine does not answer: an empty page and lost words said nothing before.
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { MachineId } from '@/next/protocol/v2';

const api = vi.hoisted(() => ({
  loadTalk: vi.fn(),
  appendLines: vi.fn(),
  watchTalk: vi.fn(() => () => undefined),
  followChat: vi.fn(),
  setFocus: vi.fn(),
  unfollowChat: vi.fn(),
}));
vi.mock('@/next/features/assistant/api', () => api);
vi.mock('@/next/features/voice-live/use-voice-state', () => ({ useVoiceState: () => [null, vi.fn()] }));
vi.mock('@/next/features/composer/composer', () => ({
  default: (p: { value: string; onChange: (v: string) => void; onSubmit: () => void }) => (
    <>
      <textarea aria-label="field" value={p.value} onChange={(e) => p.onChange(e.target.value)} />
      <button type="button" onClick={p.onSubmit}>
        send
      </button>
    </>
  ),
}));

import AssistantScreen from '@/next/features/assistant/assistant-screen';
import { resetAssistantStore } from '@/next/features/assistant/store';
import { t } from '@/next/i18n';

const talk = { rev: 1, focus: null, chats: [], lines: [] };
const draw = () => render(<AssistantScreen machine={'m1' as MachineId} onOpenDrawer={vi.fn()} />);

beforeEach(() => {
  resetAssistantStore();
  api.loadTalk.mockReset();
  api.appendLines.mockReset();
});
afterEach(cleanup);

it('says that the talk did not load and reads it again', async () => {
  api.loadTalk.mockRejectedValueOnce(new Error('502')).mockResolvedValue(talk);
  draw();
  expect((await screen.findByRole('alert')).textContent).toContain(t('next.assistant.loadFailed'));
  fireEvent.click(screen.getByRole('button', { name: t('next.assistant.retry') }));
  expect(await screen.findByText(t('next.assistant.greeting'))).toBeTruthy();
  expect(screen.queryByRole('alert')).toBeNull();
});

it('gives the words back to the field when they did not go', async () => {
  api.loadTalk.mockResolvedValue(talk);
  api.appendLines.mockRejectedValue(new Error('502'));
  draw();
  await screen.findByText(t('next.assistant.greeting'));
  const field = screen.getByLabelText('field') as HTMLTextAreaElement;
  fireEvent.change(field, { target: { value: 'Что делают чаты?' } });
  fireEvent.click(screen.getByText('send'));
  expect((await screen.findByRole('alert')).textContent).toContain(t('next.assistant.unsent'));
  expect(field.value).toBe('Что делают чаты?');
});
