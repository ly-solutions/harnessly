// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { IVoiceState } from '@/next/features/voice-live/api';
import type { MachineId } from '@/next/protocol/v2';

const voice = vi.hoisted(() => ({ state: null as Partial<IVoiceState> | null }));
vi.mock('@/next/features/voice-live/use-voice-state', () => ({
  useVoiceState: () => [voice.state, () => undefined],
}));
const nav = vi.hoisted(() => ({ goTo: vi.fn() }));
vi.mock('@/next/routes/routes', () => ({ goTo: nav.goTo, ROUTE: { settings: 'settings' } }));

const { default: VoiceStart } = await import('@/next/features/voice-live/voice-start');
const { voiceFailureAction } = await import('@/next/features/voice-live/voice-setup');

const M = 'm1' as MachineId;

afterEach(() => {
  cleanup();
  voice.state = null;
  nav.goTo.mockReset();
});

describe('the wave of the new chat (HRN-1518)', () => {
  it('stands nowhere until the state is read', () => {
    render(<VoiceStart machine={M} onStart={() => undefined} />);
    expect(document.querySelector('.hx-voice-btn')).toBeNull();
  });

  it('starts the talk when the voice is ready', () => {
    voice.state = { ready: true, subscription: true };
    const onStart = vi.fn();
    render(<VoiceStart machine={M} onStart={onStart} />);
    const btn = document.querySelector('.hx-voice-btn') as HTMLButtonElement;
    expect(btn.hasAttribute('data-off')).toBe(false);
    fireEvent.click(btn);
    expect(onStart).toHaveBeenCalled();
  });

  it('stays, quiet, with what to do when the mode is off — and leads to the settings', () => {
    voice.state = { ready: false, subscription: false };
    const onStart = vi.fn();
    render(<VoiceStart machine={M} onStart={onStart} />);
    const btn = document.querySelector('.hx-voice-btn') as HTMLButtonElement;
    expect(btn.getAttribute('aria-disabled')).toBe('true');
    expect(btn.getAttribute('aria-label')).toMatch(/Settings/);
    fireEvent.click(btn);
    expect(onStart).not.toHaveBeenCalled();
    expect(nav.goTo).toHaveBeenCalledWith({ kind: 'settings', section: 'voice' });
  });

  it('asks for the ChatGPT sign-in when the subscription route has no login', () => {
    voice.state = { ready: false, subscription: true };
    render(<VoiceStart machine={M} onStart={() => undefined} />);
    const button = screen.getByRole('button', { name: /Sign in with ChatGPT/ });
    fireEvent.click(button);
    expect(nav.goTo).toHaveBeenCalledWith({ kind: 'settings', section: 'models', item: 'chatgpt' });
  });

  it('opens the inline Gemini key form when the chosen route is not ready', () => {
    voice.state = { provider: 'gemini', hasGeminiKey: false, hasKey: true, route: '', ready: false };
    const start = vi.fn();
    render(<VoiceStart machine={M} onStart={start} />);
    fireEvent.click(screen.getByRole('button', { name: /Add a Gemini API key/ }));
    expect(start).not.toHaveBeenCalled();
    expect(nav.goTo).toHaveBeenCalledWith({ kind: 'settings', section: 'voice' });
  });

  it('points an explicit OpenAI key choice at the voice and media keys', () => {
    voice.state = { provider: 'key', hasKey: false, hasGeminiKey: true, route: '', ready: false };
    render(<VoiceStart machine={M} onStart={vi.fn()} />);
    fireEvent.click(screen.getByRole('button', { name: /Add an OpenAI API key/ }));
    expect(nav.goTo).toHaveBeenCalledWith({ kind: 'settings', section: 'models', item: 'media' });
  });

  it.each(['geminiKey', 'geminiQuota', 'providerChanged'] as const)(
    'opens voice settings after a %s refusal at call time',
    (fail) => {
      const action = voiceFailureAction(fail);
      expect(action?.label).toBe('Open settings');
      action?.onClick();
      expect(nav.goTo).toHaveBeenCalledWith({ kind: 'settings', section: 'voice' });
    },
  );
});
