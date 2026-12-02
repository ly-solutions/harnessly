// The migration to the voice assistant: which voice a chat's field gets, and the switch that decides it.
import { describe, expect, it } from 'vitest';
import { DOCK_VOICE, dockVoice, type IDockVoiceIn } from '@/next/features/voice-live/assistant-call';
import { readVoiceAssistant, VOICE_ASSISTANT_DEFAULT } from '@/next/features/voice-live/assistant-setting';

const chat: IDockVoiceIn = {
  isAssistant: false,
  isGpt: false,
  assistantOn: true,
  overBoard: false,
  ownTalk: false,
};

describe('the voice of a chat field', () => {
  it("switch on: an agent chat's button starts the assistant with that chat in focus", () => {
    expect(dockVoice(chat)).toBe(DOCK_VOICE.button);
  });

  it("a board's chat with quick edits keeps the old voice", () => {
    expect(dockVoice({ ...chat, overBoard: true })).toBe(DOCK_VOICE.agent);
  });

  it('switch off: the old voice inside the chat', () => {
    expect(dockVoice({ ...chat, assistantOn: false })).toBe(DOCK_VOICE.agent);
  });

  it('an old talk of the chat going on is not cut', () => {
    expect(dockVoice({ ...chat, ownTalk: true })).toBe(DOCK_VOICE.agent);
  });

  it("the ChatGPT voice and the assistant's own screen are not touched by the switch", () => {
    expect(dockVoice({ ...chat, isGpt: true })).toBe(DOCK_VOICE.gpt);
    expect(dockVoice({ ...chat, isGpt: true, assistantOn: false })).toBe(DOCK_VOICE.gpt);
    expect(dockVoice({ ...chat, isAssistant: true, assistantOn: false })).toBe(DOCK_VOICE.assistant);
  });
});

describe('the voiceAssistant setting', () => {
  it('is on by default', () => {
    expect(VOICE_ASSISTANT_DEFAULT).toBe(true);
    expect(readVoiceAssistant({})).toBe(true);
    expect(readVoiceAssistant({ voiceSettings: { engine: 'auto' } })).toBe(true);
    expect(readVoiceAssistant(null)).toBe(true);
  });

  it('reads only a boolean', () => {
    expect(readVoiceAssistant({ voiceSettings: { voiceAssistant: false } })).toBe(false);
    expect(readVoiceAssistant({ voiceSettings: { voiceAssistant: 'no' } })).toBe(true);
  });
});
