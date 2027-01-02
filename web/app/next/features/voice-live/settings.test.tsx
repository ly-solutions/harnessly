// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { onVoiceState, settingsOf, type IVoiceState } from '@/next/features/voice-live/api';
import VoiceLiveSettings from '@/next/features/voice-live/settings';
import VoiceStart from '@/next/features/voice-live/voice-start';
import { pinLocale } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';

vi.mock('@/next/features/voice-live/mascot-pick', () => ({ default: () => null }));
vi.mock('@/next/features/voice-live/wake-settings', () => ({ default: () => null }));
vi.mock('@/next/features/voice-live/settings-session', () => ({ default: () => null }));

const machine = 'one' as MachineId;
const other = 'two' as MachineId;
const state: IVoiceState = {
  subscription: false,
  signedIn: false,
  hasKey: false,
  hasGeminiKey: false,
  provider: '',
  route: '',
  ready: false,
  voice: 'cove',
  voices: ['cove'],
  model: 'gpt-live-1.1-codex',
  models: ['gpt-live-1.1-codex'],
  talk: 'text',
  head: 'h',
  barge: false,
  about: 'Keep it brief',
  notes: true,
  delivery: 'narrate',
  effort: 'instant',
  efforts: ['instant'],
};
const gemini: IVoiceState = {
  ...state,
  provider: 'gemini',
  voice: 'Kore',
  voices: ['Kore', 'Puck'],
  model: 'gemini-live-1',
  models: ['gemini-live-1'],
};
const ready: IVoiceState = { ...gemini, hasGeminiKey: true, ready: true, route: 'gemini' };
const none = { configured: false, tail: null };
const keys = (configured: boolean) => ({
  keys: {
    openai: none,
    yandex: none,
    'yandex-folder': none,
    gemini: configured ? { configured: true, tail: '…DEMO' } : none,
  },
});

const request = vi.fn<typeof fetch>();
const replies = (...values: unknown[]) => {
  for (const value of values) request.mockResolvedValueOnce(Response.json(value));
};
const body = (index: number) => JSON.parse(String(request.mock.calls[index][1]?.body));
const button = (name: string | RegExp) => screen.findByRole('button', { name });

beforeEach(() => {
  pinLocale('en');
  vi.stubGlobal('fetch', request);
});
afterEach(() => {
  cleanup();
  pinLocale(null);
  vi.unstubAllGlobals();
  request.mockReset();
});

describe('live voice provider settings', () => {
  it('keeps the switch and sends no provider to a machine without Gemini support', async () => {
    const legacy = { ...state, provider: undefined, hasGeminiKey: undefined };
    replies(legacy, { ...legacy, subscription: true });
    render(<VoiceLiveSettings machine={machine} />);
    const toggle = await screen.findByRole('switch', { name: /Voice mode on the subscription/ });
    expect(screen.queryByText('Voice provider')).toBeNull();
    fireEvent.click(toggle);
    await screen.findByText(/Sign in to Codex with ChatGPT/);
    expect(body(1)).toMatchObject({ subscription: true, noBarge: true });
    expect(body(1)).not.toHaveProperty('provider');
  });

  it.each([
    ['gemini', /^Gemini Live API key/, false],
    ['key', /^OpenAI API key/, false],
    ['subscription', /^ChatGPT subscription/, true],
  ] as const)('saves an explicit %s selection and keeps unrelated settings', async (provider, name, on) => {
    replies(state, { ...state, provider, subscription: on });
    render(<VoiceLiveSettings machine={machine} />);
    fireEvent.click(await button('Not chosen'));
    expect(screen.getAllByRole('option')).toHaveLength(3);
    expect(screen.getByRole('option', { name: /^ChatGPT subscription/ }).textContent).toContain('risk');
    fireEvent.click(screen.getByRole('option', { name }));
    await button(name);
    expect(request.mock.calls[1][0]).toMatch(/\/voice\/live\/settings\?machine=one$/);
    expect(request.mock.calls[1][1]?.method).toBe('PUT');
    expect(body(1)).toEqual({ ...settingsOf(state), provider, subscription: on });
  });

  it('can pin the automatic OpenAI fallback even when the active route stays the same', async () => {
    const fallback = { ...state, hasKey: true, subscription: true, ready: true, route: 'key' as const };
    replies(fallback, { ...fallback, provider: 'key', subscription: false });
    render(<VoiceLiveSettings machine={machine} />);
    fireEvent.click(await button('Auto · OpenAI API key'));
    fireEvent.click(screen.getByRole('option', { name: /^OpenAI API key/ }));
    await button('OpenAI API key');
    expect(body(1)).toMatchObject({ provider: 'key', subscription: false });
    expect(settingsOf(fallback).provider).toBe('');
  });

  it('keeps Gemini selected when changing its voice without a subscription', async () => {
    replies(ready, keys(true), { ...ready, voice: 'Puck' });
    render(<VoiceLiveSettings machine={machine} />);
    await screen.findByText('Gemini API key saved …DEMO');
    fireEvent.click(await button('Kore'));
    fireEvent.click(screen.getByRole('option', { name: 'Puck' }));
    await button('Puck');
    expect(body(2)).toMatchObject({ provider: 'gemini', subscription: false, voice: 'Puck' });
    expect(body(2)).not.toHaveProperty('hasGeminiKey');
  });

  it('updates an open voice button on save and confirmed removal, only on the right machine', async () => {
    replies(gemini, gemini, keys(true), ready, keys(false), gemini);
    const unrelated = vi.fn();
    const off = onVoiceState(other, unrelated);
    try {
      render(
        <>
          <VoiceLiveSettings machine={machine} />
          <VoiceStart machine={machine} onStart={vi.fn()} />
        </>,
      );
      await button(/Add a Gemini API key/);
      expect(screen.getByRole('link', { name: /Google AI Studio/ }).getAttribute('href')).toBe(
        'https://aistudio.google.com/apikey',
      );
      expect(screen.getByText(/Google receives audio/).textContent).toContain('improve its products');
      const input = screen.getByLabelText('Gemini Live API key') as HTMLInputElement;
      expect(input.type).toBe('password');
      fireEvent.change(input, { target: { value: '  example-only-DEMO  ' } });
      fireEvent.click(await button('Connect'));
      expect(input.value).toBe('');
      await button('Voice mode in a new chat');
      expect(await button('Kore')).toBeTruthy();
      expect(screen.getByText('Gemini API key saved …DEMO')).toBeTruthy();
      expect(request.mock.calls[2][0]).toMatch(/\/voice\/keys\/gemini\?machine=one$/);
      expect(request.mock.calls[2][1]?.method).toBe('PUT');
      expect(body(2)).toEqual({ key: 'example-only-DEMO' });
      expect(document.body.textContent).not.toContain('example-only-DEMO');
      fireEvent.click(await button('Delete key'));
      expect(request).toHaveBeenCalledTimes(4);
      fireEvent.click(await button('Delete for sure?'));
      await button(/Add a Gemini API key/);
      expect(screen.queryByRole('button', { name: 'Kore' })).toBeNull();
      expect(request.mock.calls[4][0]).toMatch(/\/voice\/keys\/gemini\?machine=one$/);
      expect(request.mock.calls[4][1]?.method).toBe('DELETE');
      expect(request.mock.calls[4][1]?.body).toBeUndefined();
      expect(unrelated).not.toHaveBeenCalled();
    } finally {
      off();
    }
  });

  it('clears a rejected key and does not claim the route is ready', async () => {
    replies(gemini);
    request.mockResolvedValueOnce(Response.json({ error: 'rejected' }, { status: 400 }));
    render(<VoiceLiveSettings machine={machine} />);
    const input = (await screen.findByLabelText('Gemini Live API key')) as HTMLInputElement;
    fireEvent.change(input, { target: { value: 'example-only-DEMO' } });
    fireEvent.click(await button('Connect'));
    await screen.findByText('Could not save the key');
    expect(input.value).toBe('');
    expect(screen.queryByRole('button', { name: 'Kore' })).toBeNull();
    expect(request).toHaveBeenCalledTimes(2);
  });

  it('discards a draft key when switching machines', async () => {
    replies(gemini, gemini);
    const view = render(<VoiceLiveSettings machine={machine} />);
    const first = await screen.findByLabelText('Gemini Live API key');
    fireEvent.change(first, { target: { value: 'example-only-DEMO' } });
    view.rerender(<VoiceLiveSettings machine={other} />);
    await waitFor(() => expect(screen.getByLabelText('Gemini Live API key')).not.toBe(first));
    expect((screen.getByLabelText('Gemini Live API key') as HTMLInputElement).value).toBe('');
    expect(request.mock.calls[1][0]).toMatch(/\/voice\/live\?machine=two$/);
  });
});
