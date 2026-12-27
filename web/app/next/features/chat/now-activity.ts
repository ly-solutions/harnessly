// The live tail reports public events. Free text (even the summary of a tool) can contain command arguments.
import type { Entry, Ms, Now } from '@/next/features/chat/types';
import { t } from '@/next/i18n';
import { elapsed } from '@/next/i18n/format';

// A screen sample can outlive the operation. After a quiet stretch report its age, not a guess about progress.
const FRESH_MS = 30_000;

const toolLabel = (tool: string): string => {
  const name = tool.replace(/^mcp__[\w-]+__/, '').replace(/^functions\./, '');
  if (/^(bash|shell|exec|exec_command|shell_command|local_shell|command|run)$/i.test(name))
    return t('next.now.run');
  if (/^(read|read_file|view|cat|notebookread)$/i.test(name)) return t('next.now.read');
  if (/^(edit|write|multiedit|apply_patch|notebookedit|str_replace)$/i.test(name)) return t('next.now.edit');
  if (/^(grep|glob|search|ls|find|web_?search)$/i.test(name)) return t('next.now.search');
  if (/^(web_?fetch|fetch|chrome_\w+)$/i.test(name)) return t('next.now.web');
  if (/^(task|agent|delegate_task|spawn_agent)$/i.test(name)) return t('next.now.delegate');
  if (/^(todo_?write|plan|update_plan)$/i.test(name)) return t('next.now.plan');
  if (/^(wait|wait_agent|wait_conversation|write_stdin)$/i.test(name)) return t('next.now.waiting-command');
  return t('next.now.tool');
};

export const activityLabel = (now: Now | null, last: Entry | undefined, startedAt: Ms, clock: Ms): string => {
  // The client clock can still be one tick behind a step just received.
  const recent = (at: Ms) => at >= startedAt && at <= clock + 1_000;
  const step = last && recent(last.at) ? last : null;
  const sample = now && recent(now.at) && (now.phase || now.action || now.word) ? now : null;
  if (sample && (!step || sample.at >= step.at) && clock - sample.at < FRESH_MS) {
    if (sample.phase === 'hooks' || sample.phase === 'waiting-command') return t(`next.now.${sample.phase}`);
    if (sample.action && (!step || sample.at > step.at)) return toolLabel(sample.action.tool);
    if (sample.phase) return t(`next.now.${sample.phase}`);
    if (sample.word) return t('next.now.writing');
  }

  if (step && clock - step.at < FRESH_MS) {
    if (step.t === 'tool' && step.ok === null) return toolLabel(step.tool);
    if (step.t === 'subagent' && step.status === 'running') return t('next.now.subagent');
  }
  const at = Math.max(step?.at ?? 0, sample?.at ?? 0);
  if (!at) return t('next.now.starting');
  const time = elapsed(Math.max(0, clock - at));
  if (step?.t === 'tool' && step.ok === false && step.at === at) return t('next.now.lastFailed', { time });
  return t('next.now.last', { time });
};
