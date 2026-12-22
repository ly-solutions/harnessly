// @vitest-environment jsdom
import { cleanup, render } from '@testing-library/react';
import { afterEach, describe, expect, it } from 'vitest';
import GateAnswerRow from '@/next/features/chat/gate-answer';
import type { GateAnswer } from '@/next/protocol/v2';

afterEach(cleanup);

const answer = (over: Partial<GateAnswer> = {}): GateAnswer => ({
  at: 1,
  gateId: 'p:1',
  by: 'tab-lead',
  byTitle: 'Release',
  decision: 'allow',
  tool: 'Bash',
  what: '$ make',
  ...over,
});
const text = (a: GateAnswer) => render(<GateAnswerRow answer={a} />).container.textContent;

describe('a card another chat answered, in the feed', () => {
  it('says which chat allowed what', () => {
    expect(text(answer())).toBe('The chat “Release” allowed once$ make');
  });
  it('says why it refused', () => {
    expect(text(answer({ decision: 'deny', reason: 'that folder is live' }))).toContain('refused');
    cleanup();
    expect(text(answer({ decision: 'deny', reason: 'that folder is live' }))).toContain(
      'that folder is live',
    );
  });
  it('names a chat without a title by its id', () => {
    expect(
      text(answer({ byTitle: undefined, decision: 'pick', what: 'Which database?', reason: 'SQLite' })),
    ).toBe('The chat “tab-lead” answeredWhich database?SQLite');
  });
});
