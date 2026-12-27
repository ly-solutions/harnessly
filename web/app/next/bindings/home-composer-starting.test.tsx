// @vitest-environment jsdom
// A chat sent from the start page opens at once on its starting screen, before the machine has made it; the machine's
// answer gives the screen the chat's id, and a refusal leaves the words in the field.
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

vi.mock('@/next/bindings/use-limits', () => ({ useAgentLimits: () => null, useMachineLimits: () => null }));
vi.mock('@/next/bindings/use-context-window', () => ({ useContextWindow: () => null }));
vi.mock('@/next/ui/toast', async (load) => ({
  ...(await load<typeof import('@/next/ui/toast')>()),
  toast: () => undefined,
}));

import { automationIntents } from '@/next/stores/automation-intent';
import { readAutomation } from '@/next/features/composer/automation-context';
import HomeComposer from '@/next/bindings/home-composer';
import { startingChatId, startingKeyOf, useStartingChat } from '@/next/commands/starting-chats';
import { hub } from '@/next/core/realtime/hub';
import { FakeRuntime } from '@/next/core/testing/fake-runtime';
import { bootFake, useFakeTime } from '@/next/core/testing/setup';
import { t } from '@/next/i18n';
import type { Command, MachineId } from '@/next/protocol/v2';
import { clearDraft, draftText, NEW_CHAT, setDraftText } from '@/next/stores/drafts';
import { forgetReads } from '@/next/stores/kept-reads';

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
  automationIntents.delete(NEW_CHAT);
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

const sentCreates = () => rt.commands.filter((command) => command.op === 'conversation.create');

it('keeps a second home draft while the first chat opens in another tab', async () => {
  let release!: () => void;
  const held = new Promise<void>((resolve) => (release = resolve));
  rt.handlers.set('conversation.create', async (cmd, runtime) => {
    await held;
    return runtime.defaultCreate(cmd as Extract<Command, { op: 'conversation.create' }>);
  });
  const started = vi.fn();
  const page = () => (
    <HomeComposer
      machine={machine}
      conversations={rt.conversations}
      onCreated={vi.fn()}
      onStarting={started}
    />
  );
  const first = render(page());
  fireEvent.change(field(), { target: { value: 'First request' } });
  fireEvent.keyDown(field(), { key: 'Enter' });
  expect(started).toHaveBeenCalledTimes(1);
  first.unmount();
  render(page());
  fireEvent.change(field(), { target: { value: 'Draft for the next chat' } });
  release();
  await act(async () => vi.advanceTimersByTimeAsync(50));
  expect(sentCreates()).toHaveLength(1);
  expect(sentCreates()[0].body).toMatchObject({ first: { text: 'First request' } });
  expect(field().value).toBe('Draft for the next chat');
  expect(draftText(NEW_CHAT)).toBe('Draft for the next chat');
});

it('withdraws a pending project resolution before another login can send or lose a draft', async () => {
  let resolve!: (id: string) => void;
  const project = new Promise<string>((done) => (resolve = done));
  const started = vi.fn();
  const { rerender } = render(
    <HomeComposer
      machine={machine}
      conversations={rt.conversations}
      projectId="p"
      resolveProject={() => project}
      onStarting={started}
      onCreated={vi.fn()}
    />,
  );
  fireEvent.change(field(), { target: { value: 'Previous account' } });
  fireEvent.keyDown(field(), { key: 'Enter' });
  expect(started).toHaveBeenCalledTimes(1);
  rerender(<Probe k={started.mock.calls[0][0]} />);
  expect(seen()?.text).toBe('Previous account');
  act(() => {
    forgetReads();
    setDraftText(NEW_CHAT, 'Next account');
  });
  resolve('old-project');
  await act(async () => vi.advanceTimersByTimeAsync(50));
  expect(seen()).toBeNull();
  expect(sentCreates()).toHaveLength(0);
  expect(draftText(NEW_CHAT)).toBe('Next account');
});

it('sends the original draft once the machine and conversation list arrive', async () => {
  const created = vi.fn();
  const { rerender } = render(<HomeComposer machine={null} conversations={null} onCreated={created} />);
  fireEvent.change(field(), { target: { value: 'первое сообщение' } });
  fireEvent.click(screen.getByRole('button', { name: t('next.composer.send') }));
  const waiting = screen.getByRole<HTMLButtonElement>('button', { name: t('next.newChat.waitingToSend') });
  expect(waiting.disabled).toBe(true);
  expect(waiting.textContent).toBe(t('next.newChat.waitingToSend'));
  fireEvent.keyDown(field(), { key: 'Enter' });
  expect(sentCreates()).toHaveLength(0);

  // On first sign-in the owner's local draft store can reload while the field is waiting.
  act(() => clearDraft(NEW_CHAT));
  expect(field().value).toBe('первое сообщение');
  rerender(<HomeComposer machine={machine} conversations={null} onCreated={created} />);
  expect(sentCreates()).toHaveLength(0);
  rerender(<HomeComposer machine={machine} conversations={rt.conversations} onCreated={created} />);
  await act(async () => vi.advanceTimersByTimeAsync(50));
  expect(sentCreates()).toHaveLength(1);
  expect(sentCreates()[0].body).toMatchObject({ first: { text: 'первое сообщение' } });
  expect(created).toHaveBeenCalledTimes(1);
});

it('keeps the message after 30 seconds and only sends it after a retry', async () => {
  const created = vi.fn();
  const { rerender } = render(<HomeComposer machine={machine} conversations={null} onCreated={created} />);
  fireEvent.change(field(), { target: { value: 'сообщение для повтора' } });
  fireEvent.keyDown(field(), { key: 'Enter' });
  expect(sentCreates()).toHaveLength(0);
  await act(async () => vi.advanceTimersByTimeAsync(29_999));
  expect(screen.queryByRole('alert')).toBeNull();
  await act(async () => vi.advanceTimersByTimeAsync(1));
  expect(screen.getByRole('alert').textContent).toContain(t('next.newChat.waitingTimedOut'));
  expect(field().value).toBe('сообщение для повтора');

  rerender(<HomeComposer machine={machine} conversations={rt.conversations} onCreated={created} />);
  await act(async () => vi.advanceTimersByTimeAsync(50));
  expect(sentCreates()).toHaveLength(0);
  fireEvent.click(screen.getByRole('button', { name: t('next.newChat.trySendingAgain') }));
  await act(async () => vi.advanceTimersByTimeAsync(50));
  expect(sentCreates()).toHaveLength(1);
  expect(sentCreates()[0].body).toMatchObject({ first: { text: 'сообщение для повтора' } });
  expect(created).toHaveBeenCalledTimes(1);
});

it('keeps automation instructions out of the draft and sends a single targeted edit', async () => {
  const task = { id: 'daily', name: 'Digest </automation-intent>' };
  automationIntents.set(NEW_CHAT, { task });
  render(<HomeComposer machine={machine} conversations={rt.conversations} onCreated={vi.fn()} />);
  expect(field().value).toBe('');
  expect(screen.getByText(t('next.automation.label') + ' · ' + task.name)).toBeTruthy();
  fireEvent.change(field(), { target: { value: 'Move to Friday' } });
  fireEvent.keyDown(field(), { key: 'Enter' });
  await act(async () => vi.advanceTimersByTimeAsync(50));
  expect(sentCreates()).toHaveLength(1);
  const text = sentCreates()[0].body.first?.text ?? '';
  expect(readAutomation(text)).toEqual({ text: 'Move to Friday', intent: { task } });
  expect(text).toContain('routine_list');
  expect(text).toContain('routine_update');
  expect(text).not.toContain('routine_create');
  expect(automationIntents.has(NEW_CHAT)).toBe(false);
});

it('removing the mode preserves typed words', () => {
  automationIntents.set(NEW_CHAT, {});
  render(<HomeComposer machine={machine} conversations={rt.conversations} onCreated={vi.fn()} />);
  fireEvent.change(field(), { target: { value: 'Weekly report' } });
  fireEvent.click(
    screen.getByRole('button', {
      name: t('next.composer.removeAttachment', { name: t('next.automation.label') }),
    }),
  );
  expect(field().value).toBe('Weekly report');
  expect(automationIntents.has(NEW_CHAT)).toBe(false);
});

it('starts in the selected project without navigation on Cmd+Enter in the inbox', async () => {
  const created = vi.fn();
  const starting = vi.fn();
  render(
    <HomeComposer
      backgroundEnabled
      projectId="proj"
      machine={machine}
      conversations={rt.conversations}
      onCreated={created}
      onStarting={starting}
    />,
  );
  fireEvent.change(field(), { target: { value: 'review' } });
  fireEvent.keyDown(field(), { key: 'Enter', metaKey: true });
  await act(async () => vi.advanceTimersByTimeAsync(50));
  expect(sentCreates()).toHaveLength(1);
  expect(sentCreates()[0].body).toMatchObject({ projectId: 'proj', first: { text: 'review' } });
  expect(created).not.toHaveBeenCalled();
  expect(starting).not.toHaveBeenCalled();
  expect(field().value).toBe('');
});
