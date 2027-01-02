import { beforeEach, expect, it, vi } from 'vitest';
import type { ConvId, MachineId } from '@/next/protocol/v2';
import { queueGuestBrowser } from './control-guest-browser';

const t = vi.hoisted(() => ({ run: vi.fn(), live: true, feature: true }));
vi.mock('@/next/commands/run', () => ({ runCommand: t.run }));
vi.mock('@/next/core/ids', () => ({ uuidv7: () => 'once' }));
vi.mock('@/next/stores/connection', () => ({
  connectionStore: { get: () => ({ k: t.live ? 'live' : 'down' }) },
}));
vi.mock('@/next/stores/conversations', () => ({
  conversationsStore: { get: () => ({ id: 'tab-one', machineId: 'm1' }) },
}));
vi.mock('@/next/stores/machines', () => ({ hasFeature: () => t.feature }));
const chat = 'tab-one' as ConvId,
  machine = 'm1' as MachineId;
const event = {
  action: 'guest' as const,
  chat,
  machine,
  device: 'dv_123abc',
  origin: 'https://example.com:8443',
  text: 'Проверь афишу',
};
beforeEach(() => {
  t.run.mockReset();
  t.live = true;
  t.feature = true;
});
it('sends one prompt with the guest device and no desktop control grant', async () => {
  t.run.mockReturnValue({ done: Promise.resolve({ k: 'done' }) });
  const first = queueGuestBrowser(chat, machine, event);
  expect(await queueGuestBrowser(chat, machine, event)).toBe(false);
  expect(await first).toBe(true);
  expect(t.run).toHaveBeenCalledTimes(1);
  const data = t.run.mock.calls[0][2];
  expect(data.desktop).toStrictEqual({ device: event.device });
  expect(data.text).toContain(event.origin);
  expect(data.text).toContain(event.text);
});
it('refuses other destinations, shell input, stale clients and offline delivery', async () => {
  for (const change of [
    { chat: 'tab-two' },
    { machine: 'other' },
    { device: 'dv_bad' },
    { origin: 'https://example.com/p' },
    { origin: 'https://foo@example.com' },
    { origin: 'http://example.com' },
    { text: ' !test' },
    { text: '/run' },
    { text: 'В серверном браузере найди расписание' },
  ])
    expect(await queueGuestBrowser(chat, machine, { ...event, ...change })).toBe(false);
  t.live = false;
  expect(await queueGuestBrowser(chat, machine, event)).toBe(false);
  t.live = true;
  t.feature = false;
  expect(await queueGuestBrowser(chat, machine, event)).toBe(false);
  expect(t.run).not.toHaveBeenCalled();
});
it('does not retry or reroute after a refusal', async () => {
  t.run.mockReturnValue({ done: Promise.resolve({ k: 'failed' }) });
  expect(await queueGuestBrowser(chat, machine, event)).toBe(false);
  expect(t.run).toHaveBeenCalledTimes(1);
});
