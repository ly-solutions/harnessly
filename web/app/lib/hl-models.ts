/** `claude-opus-5-5` → `Opus 5.5`, `claude-haiku-4-5-20251001` → `Haiku 4.5`; display names and other vendors pass through. */
export const prettyModelName = (model: string | null | undefined): string | null => {
  if (!model) return null;
  const match = model.match(/^claude-([a-z]+)((?:-\d+)*)(?:-\d{8})?$/i);
  if (!match) return model;
  const version = match[2]
    .split('-')
    .filter((part) => part && part.length < 8)
    .join('.');
  return `${match[1][0].toUpperCase()}${match[1].slice(1)}${version ? ` ${version}` : ''}`;
};
