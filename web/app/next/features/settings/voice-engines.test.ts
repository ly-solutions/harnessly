import { beforeAll, describe, expect, it } from 'vitest';
import type { SpeechKeys } from '@/next/features/providers/speech-keys';
import { accountText, engineChoices } from '@/next/features/settings/voice-engines';
import { pinLocale } from '@/next/i18n';

beforeAll(() => pinLocale('en'));

const none = { configured: false, tail: null };
const keys: SpeechKeys = { openai: none, yandex: none, 'yandex-folder': none, chatgpt: false };
const plan = (have: SpeechKeys | null) =>
  engineChoices(have, { engine: 'local', words: [] }).find((c) => c.value === 'chatgpt');

describe('the models a person may pick', () => {
  it('lets the ChatGPT plan be picked without a sign-in, for the pick leads to it', () => {
    expect(plan(keys)?.disabled).toBe(false);
    expect(plan(keys)?.sub).toBe('This machine is not signed in to ChatGPT: pick it to sign in');
    expect(plan(null)?.disabled).toBe(true);
    expect(
      engineChoices(keys, { engine: 'local', words: [] }).find((c) => c.value === 'openai')?.disabled,
    ).toBe(true);
  });

  it('names the account and its plan as far as the sign-in does', () => {
    expect(accountText({ email: 'person@example.org', plan: 'plus' })).toBe('person@example.org · Plus');
    expect(accountText({ email: 'person@example.org', plan: '' })).toBe('person@example.org');
    expect(accountText(null)).toBe('');
  });
});
