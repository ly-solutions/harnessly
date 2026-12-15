import { describe, expect, it } from 'vitest';
import { parseWidgetRefs } from './widgets';

describe('chat widget receipts', () => {
  it('keeps every card in order after preparation commands, without duplicate updates', () => {
    const command = 'cd /tmp\nharnessly widget tree --id first\nharnessly widget tree --id second';
    const output = 'ok\nwidget first shown\nwidget second shown\nwidget first changed\nwidget second shown';
    expect(parseWidgetRefs('exec_command', command, output)).toEqual(['first', 'second']);
  });

  it('accepts both spellings of the app server', () => {
    for (const server of ['harnessly-app', 'harnessly_app']) {
      expect(parseWidgetRefs(`mcp__${server}__widget_tree`, '', 'widget a shown')).toEqual(['a']);
    }
  });

  it('ignores unrelated tools, checks and changes', () => {
    expect(parseWidgetRefs('exec_command', 'echo demo', 'widget a shown')).toEqual([]);
    expect(parseWidgetRefs('Bash', 'harnessly widget check', 'widget a shown')).toEqual([]);
    expect(parseWidgetRefs('Bash', 'harnessly widget tree', 'widget a changed')).toEqual([]);
  });
});
