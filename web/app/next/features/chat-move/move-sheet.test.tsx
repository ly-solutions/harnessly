// @vitest-environment jsdom
import { createRef } from 'react';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import MoveSheet, { type IMoveSheetProps } from '@/next/features/chat-move/move-sheet';
import { MoveError, type IMoveTarget, type IMoveTargets } from '@/next/features/chat-move/api';
import { pinLocale } from '@/next/i18n';
import { PortalContext } from '@/next/ui/portal';

beforeAll(() => pinLocale('en'));
afterEach(cleanup);

const host = createRef<HTMLDivElement>();
const agents = [
  {
    provider: 'claude' as const,
    profile: '',
    short: 'Claude',
    models: [
      { id: 'fable', label: 'Fable', default: true },
      { id: 'opus', label: 'Opus', default: false },
      { id: 'claude-opus-5-6', label: 'Opus 5.6 (disabled)', default: false },
    ],
  },
];
const target = (over: Partial<IMoveTarget> = {}): IMoveTarget => ({
  machineId: 'vm2',
  name: 'Roma VM',
  online: true,
  ok: true,
  checks: [{ id: 'project', ok: true }],
  filesOk: true,
  agents,
  ...over,
});
const two = [target(), target({ machineId: 'vm3', name: 'Second VM' })];
const data = (over: Partial<IMoveTargets> = {}): IMoveTargets => ({
  source: { ok: true, project: true, dirty: false, busy: false },
  targets: [target()],
  ...over,
});
const OPUS = { provider: 'claude' as const, profile: null, id: 'opus', label: 'Opus' };
const open = (load: () => Promise<IMoveTargets>, props: Partial<IMoveSheetProps> = {}) => {
  const onMove = vi.fn().mockResolvedValue(undefined);
  const onClose = vi.fn();
  const all: IMoveSheetProps = { open: true, onClose, load, onMove, current: OPUS, ...props };
  const ui = (now: IMoveSheetProps) => (
    <PortalContext.Provider value={host}>
      <div className="hx-root" ref={host} />
      <MoveSheet {...now} />
    </PortalContext.Provider>
  );
  const { rerender } = render(ui(all));
  return {
    onMove: all.onMove as ReturnType<typeof vi.fn>,
    onClose: all.onClose as ReturnType<typeof vi.fn>,
    change: (next: Partial<IMoveSheetProps>) => rerender(ui({ ...all, ...next })),
  };
};
/** The main button, whatever it says now. */
const send = () => document.querySelector<HTMLButtonElement>('.hx-modal__foot [type="submit"]')!;
const ready = async (label: string) => {
  await waitFor(() => expect(send()?.textContent).toBe(label));
  expect(send().disabled).toBe(false);
};
const modelRow = () => document.querySelector<HTMLButtonElement>('.hx-move__pick')!;

describe('moving a chat to another machine', () => {
  it('moves to the one machine that is ready, on the chat’s own model, in one press', async () => {
    const { onMove, onClose } = open(async () => data());
    await ready('Move');
    // One machine is no choice, and the model is the chat's, not the first of the list.
    expect(screen.queryByRole('radio')).toBeNull();
    expect(modelRow().textContent).toContain('Opus');
    expect(modelRow().textContent).toContain('same as in this chat');
    fireEvent.click(send());
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(onMove).toHaveBeenCalledTimes(1);
    const choice = onMove.mock.calls[0]?.[0];
    expect(choice).toMatchObject({
      target: { machineId: 'vm2' },
      model: { id: 'opus' },
      withoutFiles: false,
    });
    expect(String(choice.opId).length).toBeGreaterThan(8);
  });

  it('keeps a machine that is down in the list, disabled, with the reason and its place', async () => {
    open(
      async () =>
        data({
          targets: [
            target({ orgName: 'Acme' }),
            target({
              machineId: 'vm3',
              name: 'Off VM',
              orgName: 'Globex',
              online: false,
              ok: false,
              code: 'machine_offline',
              checks: [],
              agents: [],
            }),
          ],
        }),
      { hostOf: (id) => (id === 'vm2' ? 'srv-1' : null) },
    );
    const off = await screen.findByRole('radio', { name: /Off VM/ });
    expect((off as HTMLButtonElement).disabled).toBe(true);
    expect(within(off).getByText('Offline')).toBeTruthy();
    expect(within(off).getByText('Globex')).toBeTruthy();
    expect(screen.getByText('srv-1, Acme')).toBeTruthy();
  });

  it('opens the models as a second step, without those turned off, and comes back with the pick', async () => {
    const { onMove } = open(async () => data());
    await ready('Move');
    fireEvent.click(modelRow());
    expect(screen.getByRole('heading', { name: 'Models on Roma VM' })).toBeTruthy();
    expect(screen.queryByText(/disabled/)).toBeNull();
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'fab' } });
    expect(screen.getAllByRole('option')).toHaveLength(1);
    fireEvent.click(screen.getByRole('option', { name: /Fable/ }));
    expect(screen.getByRole('heading', { name: 'Move the chat' })).toBeTruthy();
    expect(modelRow().textContent).not.toContain('same as in this chat');
    fireEvent.click(send());
    await waitFor(() => expect(onMove).toHaveBeenCalled());
    expect(onMove.mock.calls[0]?.[0]).toMatchObject({ model: { id: 'fable' } });
  });

  it('goes back from the models by the arrow and by Escape, without closing', async () => {
    const { onClose } = open(async () => data());
    await ready('Move');
    fireEvent.click(modelRow());
    fireEvent.click(screen.getByRole('button', { name: 'Back' }));
    expect(screen.getByRole('heading', { name: 'Move the chat' })).toBeTruthy();
    expect(document.activeElement).toBe(modelRow());
    fireEvent.click(modelRow());
    // From the box itself too: on a narrow page the field does not take the focus by itself.
    fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' });
    expect(screen.getByRole('heading', { name: 'Move the chat' })).toBeTruthy();
    expect(onClose).not.toHaveBeenCalled();
  });

  it('asks for a model when the chat’s own is not on that machine, and picks none by itself', async () => {
    const { onMove } = open(async () => data(), {
      current: { provider: 'codex', profile: null, id: 'gpt-6', label: 'GPT-6' },
    });
    await ready('Choose a model');
    expect(screen.getByText('GPT-6 is not on Roma VM')).toBeTruthy();
    fireEvent.click(send());
    expect(onMove).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('option', { name: /Fable/ }));
    await ready('Move');
  });

  it('says that the files stay when the machine lacks the commit, and the button says it too', async () => {
    const { onMove } = open(async () =>
      data({
        targets: [
          target({
            filesOk: false,
            checks: [
              { id: 'project', ok: true },
              { id: 'commit', ok: false, code: 'commit_missing' },
            ],
          }),
        ],
      }),
    );
    await ready('Move without files');
    expect(screen.getByText(/this commit is not\./)).toBeTruthy();
    fireEvent.click(send());
    await waitFor(() => expect(onMove).toHaveBeenCalled());
    expect(onMove.mock.calls[0]?.[0]).toMatchObject({ withoutFiles: true });
  });

  it('takes uncommitted changes along, unless the person leaves the files', async () => {
    const dirty = data({
      source: { ok: true, project: true, dirty: true, busy: false },
      targets: [target({ changesOk: true })],
    });
    const { onMove } = open(async () => dirty);
    await ready('Move');
    fireEvent.click(send());
    await waitFor(() => expect(onMove).toHaveBeenCalledTimes(1));
    expect(onMove.mock.calls[0]?.[0]).toMatchObject({ withChanges: true, withoutFiles: false });
    fireEvent.click(screen.getByRole('radio', { name: 'Conversation only' }));
    await ready('Move without files');
    fireEvent.click(send());
    await waitFor(() => expect(onMove).toHaveBeenCalledTimes(2));
    expect(onMove.mock.calls[1]?.[0]).toMatchObject({ withoutFiles: true });
    expect(onMove.mock.calls[1]?.[0].withChanges).toBeUndefined();
  });

  it('waits for an agent at work instead of refusing, and can stop it', async () => {
    const busy = data({
      source: { ok: false, code: 'agent_working', project: true, dirty: false, busy: true },
    });
    const load = vi.fn().mockResolvedValueOnce(busy).mockResolvedValue(data());
    const onWait = vi.fn();
    const onStop = vi.fn().mockResolvedValue(undefined);
    const { onMove, onClose, change } = open(load, { onWait, onStop, working: true });
    await ready('Move after the answer');
    fireEvent.click(screen.getByRole('button', { name: 'Stop it now' }));
    await waitFor(() => expect(onStop).toHaveBeenCalledTimes(1));
    // The agent stopped: the machines are asked again and the button is the plain one.
    change({ onWait, onStop, working: false });
    await ready('Move');
    expect(load).toHaveBeenCalledTimes(2);
    expect(onWait).not.toHaveBeenCalled();
    expect(onMove).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
  });

  it('hands a move after the answer over and closes', async () => {
    const onWait = vi.fn();
    const { onMove, onClose } = open(
      async () => data({ source: { ok: false, project: true, dirty: false, busy: true } }),
      { onWait, working: true },
    );
    await ready('Move after the answer');
    fireEvent.click(send());
    expect(onWait).toHaveBeenCalledTimes(1);
    expect(onWait.mock.calls[0]?.[0]).toMatchObject({ called: 'Roma VM', model: { id: 'opus' } });
    expect(onMove).not.toHaveBeenCalled();
    expect(onClose).toHaveBeenCalled();
  });

  it('shows why a move failed, stays open, and keeps the same operation for the retry', async () => {
    const onMove = vi
      .fn()
      .mockRejectedValueOnce(new Error('The commit is missing'))
      .mockResolvedValue(undefined);
    const { onClose } = open(async () => data(), { onMove });
    await ready('Move');
    fireEvent.click(send());
    const alert = await screen.findByRole('alert');
    expect(alert.textContent).toContain('The commit is missing');
    expect(alert.textContent).toContain('nothing is lost');
    expect(onClose).not.toHaveBeenCalled();
    await ready('Try again');
    fireEvent.click(send());
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(onMove.mock.calls[1]?.[0].opId).toBe(onMove.mock.calls[0]?.[0].opId);
  });

  it('does not say the chat stayed when nobody knows', async () => {
    const onMove = vi.fn().mockRejectedValue(new MoveError('The chat is there already', 'seal_unknown', 502));
    open(async () => data(), { onMove });
    await ready('Move');
    fireEvent.click(send());
    expect((await screen.findByRole('alert')).textContent).toBe('The chat is there already');
  });

  it('a second press while the move runs is not a second move', async () => {
    let finish: () => void = () => undefined;
    const onMove = vi.fn(() => new Promise<void>((resolve) => (finish = resolve)));
    open(async () => data(), { onMove });
    await ready('Move');
    fireEvent.click(send());
    fireEvent.click(send());
    expect(send().textContent).toBe('Moving');
    expect(onMove).toHaveBeenCalledTimes(1);
    finish();
  });

  it('says so when no other machine is connected', async () => {
    open(async () => data({ targets: [] }));
    expect(await screen.findByText('No other machines are connected.')).toBeTruthy();
    expect(send()).toBeNull();
  });

  it('lets the person retry when the machines could not be asked', async () => {
    const load = vi.fn().mockRejectedValueOnce(new Error('No connection')).mockResolvedValue(data());
    open(load);
    expect(await screen.findByText('No connection')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: /retry/i }));
    await ready('Move');
  });

  it('a machine that is off: says the chat goes on from what was saved, files are optional', async () => {
    const { onMove } = open(async () =>
      data({
        source: { ok: true, project: false, dirty: false, busy: false, offline: true, fromSnapshot: true },
      }),
    );
    await ready('Move');
    expect(screen.getByText(/last saved place/)).toBeTruthy();
    expect(screen.getByRole('radio', { name: 'Conversation only' })).toBeTruthy();
    fireEvent.click(send());
    await waitFor(() => expect(onMove).toHaveBeenCalledTimes(1));
    expect(onMove.mock.calls[0]?.[0]).toMatchObject({ withoutFiles: false });
  });

  it('keeps the picked model from machine to machine while each has it', async () => {
    const { onMove } = open(async () => data({ targets: two }));
    await ready('Move');
    fireEvent.click(modelRow());
    fireEvent.click(screen.getByRole('option', { name: /Fable/ }));
    fireEvent.click(screen.getByRole('radio', { name: /Second VM/ }));
    fireEvent.click(send());
    await waitFor(() => expect(onMove).toHaveBeenCalled());
    expect(onMove.mock.calls[0]?.[0]).toMatchObject({ target: { machineId: 'vm3' }, model: { id: 'fable' } });
  });

  it('turns the move on sleep on and off in place', async () => {
    const onSleep = vi.fn().mockResolvedValue(undefined);
    const { onClose } = open(
      async () =>
        data({
          source: { ok: true, project: true, dirty: false, busy: false, sleepMove: true, sleepTarget: '' },
          targets: [target({ changesOk: true, sleepTarget: true })],
        }),
      { onSleep },
    );
    const toggle = await screen.findByRole('switch');
    fireEvent.click(toggle);
    await waitFor(() => expect(toggle.getAttribute('aria-checked')).toBe('true'));
    expect(onSleep.mock.calls[0]?.[0]).toMatchObject({ target: { machineId: 'vm2' }, withChanges: true });
    await waitFor(() => expect((toggle as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(toggle);
    await waitFor(() => expect(onSleep).toHaveBeenLastCalledWith(null));
    expect(onClose).not.toHaveBeenCalled();
  });
});
