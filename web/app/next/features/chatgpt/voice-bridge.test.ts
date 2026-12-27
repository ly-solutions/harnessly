import { describe, expect, it, vi } from 'vitest';
import {
  GPT_VOICE_EVENT,
  gptConv,
  gptIdOf,
  gptPickOf,
  gptTargetOf,
  onGptVoice,
  setGptPick,
  tellGptScreen,
} from '@/next/features/chatgpt/voice-bridge';

describe('ChatGPT calls across machines', () => {
  it('keeps the original machine for the return link, leaving the API chat id intact', () => {
    const chat = gptConv('aa11', 'desk/one');
    expect(gptTargetOf(chat)).toEqual({ machine: 'desk/one', id: 'aa11' });
    expect(gptIdOf(chat)).toBe('aa11');
    expect(gptTargetOf('gpt:aa11')).toEqual({ id: 'aa11' });
    expect(gptTargetOf('tab-aa11')).toBeNull();
  });

  it('isolates model choices and late voice events for identical ids on two machines', () => {
    const a = gptConv('aa11', 'one');
    const b = gptConv('aa11', 'two');
    const heard = vi.fn();
    const leave = onGptVoice(b, heard);
    try {
      setGptPick(a, { model: 'sample', effort: 'high' });
      expect(gptPickOf(a).model).toBe('sample');
      expect(gptPickOf(b).model).toBe('');
      tellGptScreen(a, GPT_VOICE_EVENT.sent);
      expect(heard).not.toHaveBeenCalled();
      tellGptScreen(b, GPT_VOICE_EVENT.kept);
      expect(heard).toHaveBeenCalledWith(GPT_VOICE_EVENT.kept);
    } finally {
      leave();
      setGptPick(a, null);
    }
    tellGptScreen(b, GPT_VOICE_EVENT.sent);
    expect(heard).toHaveBeenCalledTimes(1);
  });
});
