/** Copies text or rejects; for the places that say themselves what became of it. */
export const writeClipboard = async (text: string): Promise<void> => {
  if (!(await copyToClipboard(text))) throw new Error('clipboard');
};

/** Copies text; falls back to a hidden textarea where the async clipboard is unavailable (http, old Safari). */
export const copyToClipboard = async (text: string): Promise<boolean> => {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // fall through to the textarea
  }
  const area = document.createElement('textarea');
  area.value = text;
  area.setAttribute('readonly', '');
  area.style.position = 'fixed';
  area.style.opacity = '0';
  document.body.appendChild(area);
  area.select();
  let ok = false;
  try {
    ok = document.execCommand('copy');
  } catch {
    ok = false;
  }
  area.remove();
  return ok;
};
