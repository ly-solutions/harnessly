// A hook of the person's that failed while the agent went on (internal/feed/hook.go): the notice's first line is the
// hook's name, the rest is what it printed. It is not a failure of the model, so error-text.ts must not read it.
export const HOOK_FAILED = 'hook-failed';

export const readHookNotice = (detail: string | null): { hook: string; said: string } => {
  const text = detail ?? '';
  const cut = text.indexOf('\n');
  return cut === -1
    ? { hook: text, said: '' }
    : { hook: text.slice(0, cut), said: text.slice(cut + 1).trim() };
};
