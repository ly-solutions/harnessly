// @vitest-environment jsdom
// A chat sent from the start page opens at once on its starting screen, before the machine has made it; the machine's
// answer gives the screen the chat's id, and a refusal leaves the words in the field.
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

vi.mock('@/next/bindings/use-limits', () => ({ useAgentLimits: () => null }));
vi.mock('@/next/bindings/use-context-window', () => ({ useContextWindow: () => null }));
vi.mock('@/next/ui/toast', async (load) => ({
  ...(await load<typeof import('@/next/ui/toast')>()),
  toast: () => undefined,
}));

import HomeComposer from '@/next/bindings/home-composer';
import { startingChatId, startingKeyOf, useStartingChat } from '@/next/commands/starting-chats';
import { hub } from '@/next/core/realtime/hub';
import { FakeRuntime } from '@/next/core/testing/fake-runtime';
import { bootFake, useFakeTime } from '@/next/core/testing/setup';
import { t } from '@/next/i18n';
import type { Command, MachineId } from '@/next/protocol/v2';

let rt: FakeRuntime;
let machine: MachineId;

const field = () => screen.getByRole('textbox', { name: t('next.composer.label') }) as HTMLTextAreaElement;

beforeEach(async () => {
  useFakeTime();
  window.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  })) as unknown as typeof window.matchMedia;
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
    },
  );
  rt = new FakeRuntime();
  ({ m: machine } = await bootFake({ rt }));
});
afterEach(() => {
  cleanup();
  hub.stop();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

const Probe = ({ k }: { k: string }) => (
  <output data-testid="starting">{JSON.stringify(useStartingChat(k))}</output>
);
const seen = () =>
  JSON.parse(screen.getByTestId('starting').textContent ?? 'null') as {
    text: string;
    convId: string | null;
    failed: boolean;
  } | null;

it('opens the starting screen before the machine answers, then gets the chat id', async () => {
  let release: () => void = () => undefined;
  const held = new Promise<void>((r) => (release = r));
  rt.handlers.set('conversation.create', async (cmd, r) => {
    await held;
    return r.defaultCreate(cmd as Extract<Command, { op: 'conversation.create' }>);
  });
  const keys: string[] = [];
  const created = vi.fn();
  const { rerender } = render(
    <HomeComposer
      machine={machine}
      conversations={rt.conversations}
      onCreated={created}
      onStarting={(k) => keys.push(k)}
    />,
  );
  fireEvent.change(field(), { target: { value: 'сделай отчёт' } });
  fireEvent.keyDown(field(), { key: 'Enter' });
  expect(keys).toHaveLength(1);
  expect(startingKeyOf(startingChatId(keys[0]))).toBe(keys[0]);
  rerender(<Probe k={keys[0]} />);
  expect(seen()).toMatchObject({ text: 'сделай отчёт', convId: null, failed: false });
  release();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(50);
  });
  expect(seen()?.convId).toBeTruthy();
  expect(created).not.toHaveBeenCalled();
});

it('a refused chat marks the starting screen failed and keeps the words', async () => {
  rt.handlers.set('conversation.create', () => ({ r: 'refused', code: 'internal' }));
  const keys: string[] = [];
  render(
    <HomeComposer
      machine={machine}
      conversations={rt.conversations}
      onCreated={() => undefined}
      onStarting={(k) => keys.push(k)}
    />,
  );
  fireEvent.change(field(), { target: { value: 'сделай отчёт' } });
  fireEvent.keyDown(field(), { key: 'Enter' });
  await act(async () => {
    await vi.advanceTimersByTimeAsync(50);
  });
  render(<Probe k={keys[0]} />);
  expect(seen()?.failed).toBe(true);
  expect(field().value).toBe('сделай отчёт');
});
