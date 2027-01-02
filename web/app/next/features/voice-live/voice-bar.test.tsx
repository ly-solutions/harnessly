// @vitest-environment jsdom
import { cleanup, fireEvent, render } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import VoiceBar from './voice-bar';
import { ASSISTANT_CONV } from '@/next/features/assistant/api';

const fixture = vi.hoisted(() => ({
  conv: 'assistant:',
  machine: 'm',
  floor: 'listening',
  typed: vi.fn(),
  send: vi.fn(),
}));
vi.mock('@/next/i18n', () => ({ t: (key: string) => key }));
vi.mock('@/next/commands', () => ({ sendMessage: fixture.send }));
vi.mock('@/next/features/chatgpt/api', () => ({ sendMessage: vi.fn() }));
vi.mock('@/next/features/chatgpt/voice-bridge', () => ({ gptIdOf: () => null }));
vi.mock('./voice-layer', () => ({ useVoiceDocked: () => false }));
vi.mock('./field', () => ({
  useVoiceNow: () => fixture,
  useVoiceExpanded: () => false,
  lookOf: () => 'listen',
}));
vi.mock('./voice-head', () => ({ default: () => null, headOf: () => 'listen' }));
vi.mock('./voice-acts-list', () => ({ default: () => null }));
vi.mock('@/next/ui/button', () => ({ RoundButton: () => null }));
vi.mock('@/next/ui/icon', () => ({ default: () => null }));
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});
const view = (shown: boolean) => (
  <VoiceBar controlPanel={shown} at="/" onBack={() => {}} titleOf={() => 'Assistant'} />
);
it('keeps the assistant draft while the local panel is visible and sends it to the call', () => {
  fixture.conv = ASSISTANT_CONV;
  const ui = render(view(false));
  const bar = ui.container.querySelector<HTMLElement>('.hx-voice-bar')!;
  expect(bar.hidden).toBe(false);
  fireEvent.click(ui.getByLabelText('next.chatgpt.voice.bar.message'));
  const field = ui.getByRole('textbox');
  fireEvent.change(field, { target: { value: 'my question' } });
  ui.rerender(view(true));
  expect(bar.hidden).toBe(true);
  ui.rerender(view(false));
  expect(bar.hidden).toBe(false);
  expect((ui.getByRole('textbox') as HTMLInputElement).value).toBe('my question');
  fireEvent.submit(field.closest('form')!);
  expect(fixture.typed).toHaveBeenCalledExactlyOnceWith('my question');
  expect(fixture.send).not.toHaveBeenCalled();
});
it('does not hide an ordinary live conversation when opening the assistant panel', () => {
  fixture.conv = 'tab-regular';
  const ui = render(view(true));
  expect(ui.container.querySelector<HTMLElement>('.hx-voice-bar')!.hidden).toBe(false);
});
