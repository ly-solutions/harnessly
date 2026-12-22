import { describe, expect, it } from 'vitest';
import { startMessage } from '@/next/features/composer/voice-socket';
import { withVoiceEngine } from '@/next/stores/me';

describe('the start of a dictation', () => {
  it('names the model the person picked and carries their words', () => {
    const msg = JSON.parse(
      startMessage('ru', { engine: 'openai', words: [{ word: 'Sinopia', heard: ['синопия'] }] }),
    ) as Record<string, unknown>;
    expect(msg).toEqual({
      type: 'start',
      lang: 'ru',
      engine: 'openai',
      dict: [{ word: 'Sinopia', heard: ['синопия'] }],
    });
  });

  it('says that the recording may go while the person speaks only when they agreed to it', () => {
    const live = (voice: Parameters<typeof startMessage>[1]) =>
      (JSON.parse(startMessage('ru', voice)) as Record<string, unknown>).live;
    expect(live({ engine: 'chatgpt', words: [], live: true })).toBe(true);
    expect(live({ engine: 'chatgpt', words: [] })).toBeUndefined();
  });
});

describe('picking the ChatGPT plan', () => {
  it('is the yes to words while speaking; an account that had picked it keeps what it agreed to', () => {
    expect(withVoiceEngine({ engine: 'local', words: [] }, 'chatgpt').live).toBe(true);
    expect(withVoiceEngine({ engine: 'chatgpt', words: [] }, 'chatgpt').live).toBeUndefined();
    expect(withVoiceEngine({ engine: 'chatgpt', words: [], live: false }, 'chatgpt').live).toBe(false);
    // a no is kept while another model is picked
    const no = withVoiceEngine({ engine: 'chatgpt', words: [], live: false }, 'local');
    expect(withVoiceEngine(no, 'chatgpt').live).toBe(false);
    expect(withVoiceEngine({ engine: 'chatgpt', words: [] }, 'local')).toEqual({
      engine: 'local',
      words: [],
    });
  });
});
