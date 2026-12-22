// @vitest-environment jsdom
// Where a machine keeps its safe, on Settings → Machines: from the runtime's answers to what the buttons send.
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import SafePlace from '@/next/bindings/settings-safe-place';
import { pinLocale } from '@/next/i18n';

const place = (more: object = {}) => ({
  place: 'local',
  state: 'offer',
  message: 'The keys you add here do not reach your other machines.',
  chosen: false,
  canMove: true,
  canReturn: false,
  left: [],
  ...more,
});
const onHub = (more: object = {}) =>
  place({
    place: 'hub',
    state: 'hub',
    message: 'The same everywhere.',
    chosen: true,
    canMove: false,
    canReturn: true,
    ...more,
  });
const clash = {
  id: 'deploy',
  name: 'deploy',
  reason: 'clash',
  message: 'Two values.',
  choices: ['here', 'hub'],
};

/** What GET answers; undefined: a runtime of before, with no such route. */
let now: object | null | undefined;
let answers: { body: object; status?: number }[];
let calls: string[];

const json = (body: object, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } });

beforeEach(() => {
  pinLocale('en');
  now = place();
  answers = [];
  calls = [];
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (_input, init) => {
    if ((init?.method ?? 'GET').toUpperCase() === 'POST') {
      calls.push(String(init?.body));
      const next = answers.shift();
      return json(next?.body ?? { error: 'failed' }, next?.status);
    }
    if (now === undefined) return json({ error: 'not-found' }, 404);
    return json(now === null ? {} : { safe: now });
  });
});
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

let machines = 0;
const open = async (onMoved?: () => void) => {
  await act(async () => {
    render(<SafePlace machine={`s${++machines}`} onMoved={onMoved} />);
  });
};
const button = (name: string) => screen.queryByRole('button', { name });
const press = (name: string) =>
  act(async () => {
    fireEvent.click(screen.getByRole('button', { name }));
  });

describe('the safe of a machine, in Settings → Machines', () => {
  it('says what does not reach the other machines, and moves by a press', async () => {
    const onMoved = vi.fn();
    answers = [{ body: { safe: onHub({ left: [clash], stays: 2 }) } }];
    await open(onMoved);
    expect(screen.getByText('The keys you add here do not reach your other machines.')).toBeTruthy();
    expect(
      screen.getByText(/copied to your folder on the hub and appear on your other machines/),
    ).toBeTruthy();
    // The MCP services go with the move, sign-ins and all.
    expect(screen.getByText(/MCP services go too/)).toBeTruthy();
    await press("Move to the hub's safe");
    expect(calls).toEqual(['{"to":"hub"}']);
    expect(onMoved).toHaveBeenCalledTimes(1);
    expect(button("Move to the hub's safe")).toBeNull();
    expect(screen.getByText('Two values.')).toBeTruthy();
    expect(screen.getByText(/Sign-ins of connectors .* stay on this machine/)).toBeTruthy();
    expect(screen.queryByText(/MCP servers stay on this machine/)).toBeNull();
  });

  it('lets the person choose one of two values', async () => {
    now = onHub({ left: [clash, { id: 'k', name: 'k', message: 'Before you.', choices: [] }] });
    answers = [{ body: { safe: onHub({ left: [] }) } }];
    await open();
    expect(screen.getAllByRole('button', { name: /^(Use|Put) / })).toHaveLength(2);
    // Whom the choice reaches is said before the press.
    expect(screen.getByText(/all your machines use it from then on/)).toBeTruthy();
    await press("Put this machine's on all machines");
    expect(calls).toEqual(['{"name":"deploy","use":"here"}']);
    expect(screen.queryByText('Two values.')).toBeNull();
    expect(screen.queryByText(/all your machines use it from then on/)).toBeNull();
  });

  it('goes on with a move that was cut short, and says why it stops', async () => {
    now = place({ state: 'unfinished' });
    answers = [{ body: { error: 'away', message: 'The hub does not answer.' }, status: 409 }];
    await open();
    await press('Go on with the move');
    expect(screen.getByRole('alert').textContent).toContain('The hub does not answer.');
    expect(button('Go on with the move')).toBeTruthy();
    expect(screen.queryByText('Go back without the hub')).toBeNull();
  });

  it('has a way back, also while the hub is away', async () => {
    now = onHub();
    answers = [
      { body: { error: 'away', message: 'The hub does not answer.' }, status: 409 },
      { body: { safe: place({ chosen: true }) } },
    ];
    await open();
    await press("Back to this machine's file");
    const again = screen.getAllByRole('button', { name: "Back to this machine's file" });
    expect(again).toHaveLength(2);
    await act(async () => {
      fireEvent.click(again[1]!);
    });
    expect(calls).toEqual(['{"to":"local","anyway":false}', '{"to":"local","anyway":true}']);
    expect(button("Move to the hub's safe")).toBeTruthy();
  });

  it('says why it cannot, without a button', async () => {
    now = place({ state: 'blocked', canMove: false, message: 'The hub does not answer.' });
    await open();
    expect(screen.getByText('The hub does not answer.')).toBeTruthy();
    expect(screen.queryAllByRole('button')).toHaveLength(0);
  });

  it.each([
    ['a runtime of before', undefined],
    ['a machine in no hub', null],
    ['a hub without a safe', place({ state: 'none', canMove: false })],
    ["a machine with the hub's safe from the start", onHub({ chosen: false })],
  ])('shows nothing on %s', async (_, answer) => {
    now = answer;
    await open();
    expect(screen.queryByText('Safe of this machine')).toBeNull();
  });
});
