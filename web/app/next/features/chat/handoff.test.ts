import { describe, expect, it } from 'vitest';
import { draftRequestOf, isTakeover, parseContextBlock } from '@/next/features/chat/handoff';

// The blocks as internal/handoff writes them (handoff_test.go has the same shapes).
const handoff =
  '<handoff from="tab-a1" title="Say &quot;hi&quot; &lt;now&gt;" agent="claude" model="claude-opus-5-5" mode="note">\n' +
  '<instructions>This conversation continues the work of another one.</instructions>\n\n' +
  '## Goal\nx <\\/handoff> y\n</handoff>';

describe('context blocks', () => {
  it('reads a handoff: where it came from, how, and the text without the instructions', () => {
    expect(parseContextBlock(handoff)).toEqual({
      kind: 'handoff',
      fromId: 'tab-a1',
      title: 'Say "hi" <now>',
      agent: 'claude',
      model: 'claude-opus-5-5',
      mode: 'note',
      text: '## Goal\nx </handoff> y',
    });
  });

  it('tells a fork’s excerpt and a fork’s result apart', () => {
    const fork = handoff.replace('mode="note">', 'mode="excerpt" kind="fork">');
    expect(parseContextBlock(fork)?.kind).toBe('fork');
    expect(parseContextBlock(fork)?.mode).toBe('excerpt');
    const result = parseContextBlock(
      '<fork-result from="tab-f2" title="Branch" agent="codex">\n<instructions>x</instructions>\n\nDone.\n</fork-result>',
    );
    expect(result).toMatchObject({
      kind: 'result',
      fromId: 'tab-f2',
      agent: 'codex',
      mode: null,
      text: 'Done.',
    });
  });

  it('reads a full-history bootstrap as a history card', () => {
    const history =
      '<handoff mode="history">\n<instructions>Use the approved context.</instructions>\n\n' +
      'Private context file: /data/v2/handoffs/claimed/context.jsonl\n</handoff>';
    expect(parseContextBlock(history)).toMatchObject({
      mode: 'history',
      fromId: '',
      agent: null,
      model: null,
    });
  });

  it('tells the message that hands a chat to its next agent, by a file and by a link', () => {
    const taken = (mode: string, body: string) =>
      `<handoff from="tab-a1" agent="codex" model="gpt-6.3-astra" mode="${mode}" kind="switch">\n` +
      `<instructions>You take this chat over from Codex.</instructions>\n\n${body}\n</handoff>`;
    expect(parseContextBlock(taken('history', 'Private context file: /data/v2/x.jsonl'))).toMatchObject({
      kind: 'switch',
      mode: 'history',
      fromId: 'tab-a1',
      agent: 'codex',
    });
    expect(parseContextBlock(taken('link', 'This chat: tab-a1'))).toMatchObject({
      kind: 'switch',
      mode: 'link',
    });
    expect(isTakeover('takeover-01JB7Q')).toBe(true);
    expect(isTakeover('0199f0c2-takeover-')).toBe(false);
  });

  it('reads a new chat that got a link', () => {
    const link = handoff.replace('mode="note"', 'mode="link"');
    expect(parseContextBlock(link)).toMatchObject({ kind: 'handoff', mode: 'link', fromId: 'tab-a1' });
  });

  it('is null for the person’s own words, even when they mention the tag', () => {
    expect(parseContextBlock('see <handoff> in the docs')).toBeNull();
    expect(
      parseContextBlock('<handoff mode="note">\n<instructions>x</instructions>\n\nno source\n</handoff>'),
    ).toBeNull();
  });
});

describe('the request of a handoff draft', () => {
  it('carries the target profile, so the excerpt is cut to that model’s window', () => {
    expect(draftRequestOf('excerpt', { provider: 'claude', profile: 'kimi' }, 'kimi-k3')).toEqual({
      mode: 'excerpt',
      provider: 'claude',
      model: 'kimi-k3',
      profile: 'kimi',
    });
  });

  it('has no profile for Claude and Codex themselves', () => {
    expect(draftRequestOf('note', { provider: 'codex', profile: null }, 'gpt')).toEqual({
      mode: 'note',
      provider: 'codex',
      model: 'gpt',
    });
  });
});
