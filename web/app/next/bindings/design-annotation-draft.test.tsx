// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import ChatDock from '@/next/bindings/chat-dock';
import { usePaneStage } from '@/next/bindings/pane-stage';
import { useSiteStage, type IStageOptions } from '@/next/bindings/site-stage';
import { hub } from '@/next/core/realtime/hub';
import { FakeRuntime } from '@/next/core/testing/fake-runtime';
import { bootFake, useFakeTime } from '@/next/core/testing/setup';
import type { IPicked } from '@/next/features/designly/page-bridge';
import { NOTE_OUT_MS } from '@/next/features/designly/site-notes';
import type { ISiteStage } from '@/next/features/designly/site-view';
import { t } from '@/next/i18n';
import type { ConvId, MachineId } from '@/next/protocol/v2';

vi.mock('@/next/bindings/use-limits', () => ({ useAgentLimits: () => null }));
vi.mock('@/next/bindings/use-context-window', () => ({ useContextWindow: () => null }));

const conv = 'tab-k3Jx9QmZ' as ConvId;
let machine: MachineId;
let runtime: FakeRuntime;

function Board({ stage }: { stage: ISiteStage }) {
  const pick = (name: string) => {
    const picked: IPicked = {
      id: null,
      look: null,
      selector: '#' + name,
      tag: 'button',
      text: name,
      rect: { x: 0, y: 0, width: 10, height: 10 },
      component: null,
      html: '<button />',
    };
    stage.onPicked(picked, { x: 0, y: 12, top: 0, right: false });
  };
  return (
    <>
      {['Total', 'Details'].map((name) => (
        <button key={name} onClick={() => pick(name)}>
          {name}
        </button>
      ))}
      {stage.overlay}
    </>
  );
}

function BesideChat({ options }: { options: IStageOptions }) {
  const stage = usePaneStage(options);
  return (
    <>
      <Board stage={stage} />
      <ChatDock conv={conv} machine={machine} />
    </>
  );
}

function DesignChat({ options }: { options: IStageOptions }) {
  const stage = useSiteStage(options);
  return (
    <>
      <Board stage={stage} />
      {stage.deckChat}
    </>
  );
}

beforeEach(async () => {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
  vi.stubGlobal('matchMedia', (media: string) => ({
    media,
    matches: false,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  }));
  useFakeTime();
  runtime = new FakeRuntime();
  // This scenario starts in a chat that is ready to accept a prompt.
  const snapshot = runtime.convs.get(conv)!;
  runtime.convs.set(conv, { ...snapshot, questions: [], permissions: [] });
  ({ m: machine } = await bootFake({ rt: runtime }));
});
afterEach(() => {
  cleanup();
  hub.stop();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it.each([
  { name: 'right pane', Host: BesideChat, linked: true, text: '' },
  { name: 'linked design chat', Host: DesignChat, linked: true, text: '' },
  { name: 'new design chat', Host: DesignChat, linked: false, text: '' },
  { name: 'design with typed text', Host: DesignChat, linked: true, text: 'Update both controls' },
])('stages two annotations and sends one message from the $name', async ({ name, Host, linked, text }) => {
  const options = {
    machine,
    design: name,
    fromChat: linked ? conv : null,
    dir: '/project',
    tied: [],
    title: name,
    pageUrl: '/home',
    port: 4000,
  };
  render(<Host options={options} />);
  const field = () => screen.getByRole('textbox', { name: t('next.composer.label') }) as HTMLTextAreaElement;
  if (text) fireEvent.change(field(), { target: { value: text } });
  const sent = () =>
    runtime.commands.flatMap((cmd) => {
      if (cmd.op === 'send') return [cmd.body.text];
      if (cmd.op === 'conversation.create' && cmd.body.first) return [cmd.body.first.text];
      return [];
    });
  for (const [index, name] of ['Total', 'Details'].entries()) {
    fireEvent.click(screen.getByRole('button', { name }));
    const card = screen.getByRole('dialog', { name: t('next.notes.dialog') });
    const input = within(card).getByRole('textbox');
    fireEvent.change(input, { target: { value: 'Adjust ' + name } });
    if (name === 'Total') fireEvent.click(within(card).getByRole('button', { name: t('next.notes.attach') }));
    else fireEvent.keyDown(input, { key: 'Enter' });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(NOTE_OUT_MS * 3);
    });
    expect(sent()).toHaveLength(0);
    expect(
      screen.getByRole('button', { name: t('next.composer.note.chip', { n: index + 1, name }) }),
    ).toBeDefined();
    expect(field().value).toBe(text);
  }
  if (!linked) fireEvent.click(screen.getByRole('button', { name: t('next.composer.send') }));
  else fireEvent.keyDown(field(), { key: 'Enter' });
  await act(async () => {
    await vi.advanceTimersByTimeAsync(80);
  });
  const messages = sent();
  expect(messages).toHaveLength(1);
  expect(messages[0]).toContain('Adjust Total');
  expect(messages[0]).toContain('Adjust Details');
  expect(messages[0].match(/<annotation\b/g)).toHaveLength(2);
  expect(messages[0]).toContain('n="1"');
  expect(messages[0]).toContain('n="2"');
  if (text) expect(messages[0]).toContain(text);
});
