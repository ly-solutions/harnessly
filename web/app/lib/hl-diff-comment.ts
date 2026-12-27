import { oneLineSafe, stripControlChars } from '@/lib/terminal-safe-text';
import { clip } from '@/lib/hl-preview/bridge-core';
import { plural, t } from '@/lib/i18n';

const MAX_LINES = 80;
const MAX_LINE = 400;
const MARKER = { add: '+', del: '-', ctx: ' ' } as const;

export type TDiffLineKind = keyof typeof MARKER;

export interface IDiffLine {
  kind: TDiffLineKind;
  oldNo: number | null;
  newNo: number | null;
  text: string;
}

export interface IDiffComment {
  id: string;
  /** Order within the tab, from 1 again after a clear. */
  n: number;
  file: string;
  repo: string | null;
  /** Short sha when the diff is a commit's; null for uncommitted changes. */
  commit: string | null;
  lines: readonly IDiffLine[];
  comment: string;
}

export interface IDiffSpan {
  side: 'new' | 'old';
  from: number;
  to: number;
}

/** The range the agent can find in the file: new numbers, or the old ones when only deleted lines are selected. */
export const diffSpan = (lines: readonly IDiffLine[]): IDiffSpan | null => {
  const added = lines.flatMap((line) => (line.newNo === null ? [] : [line.newNo]));
  if (added.length) return { side: 'new', from: Math.min(...added), to: Math.max(...added) };
  const removed = lines.flatMap((line) => (line.oldNo === null ? [] : [line.oldNo]));
  return removed.length ? { side: 'old', from: Math.min(...removed), to: Math.max(...removed) } : null;
};

const spanText = ({ from, to }: IDiffSpan): string => (from === to ? String(from) : `${from}-${to}`);

const escapeMarkup = (text: string): string =>
  text.replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[c] ?? c);

const unescapeMarkup = (text: string): string =>
  text.replace(
    /&(quot|gt|lt|amp);/g,
    (_, name: string) => ({ quot: '"', gt: '>', lt: '<', amp: '&' })[name] ?? '',
  );

/** Free text stays readable; only a closing tag that would end the block early is broken up. */
const keepInside = (text: string): string => text.replace(/<\/(diff-comment)/gi, '<\\/$1');

const fenceFor = (fragment: string): string => {
  const longest = Math.max(0, ...(fragment.match(/`+/g) ?? []).map((run) => run.length));
  return '`'.repeat(Math.max(3, longest + 1));
};

const labelOf = (file: string, range: string | null, old: boolean): string => {
  const name = file.split('/').at(-1) ?? file;
  return range ? (old ? t('lib.hlDiffComment.oldRange', { name, range }) : `${name}:${range}`) : name;
};

/** One comment as the agent reads it: where, the diff fragment as `git diff` shows it, then what the person wants. */
export const formatDiffComment = ({ n, file, repo, commit, lines, comment }: IDiffComment): string => {
  const span = diffSpan(lines);
  const clean = stripControlChars(comment);
  const attributes = [
    ['n', String(n)],
    ['file', file],
    ...(span
      ? [
          ['lines', spanText(span)],
          ['side', span.side],
        ]
      : []),
    ...(repo ? [['repo', repo]] : []),
    ...(commit ? [['commit', commit]] : []),
  ]
    .map(([name, value]) => `${name}="${escapeMarkup(oneLineSafe(value))}"`)
    .join(' ');
  const shown = lines
    .slice(0, MAX_LINES)
    .map((line) => keepInside(`${MARKER[line.kind]}${clip(stripControlChars(line.text), MAX_LINE)}`));
  const hidden = lines.length - shown.length;
  const fence = fenceFor(shown.join('\n'));
  return [
    `<diff-comment ${attributes}>`,
    `${fence}diff`,
    ...shown,
    fence,
    ...(hidden > 0 ? [`… ${plural(hidden, 'lib.hlDiffComment.moreLines')}`] : []),
    ...(clean.trim() ? [`comment: ${keepInside(clean.trim())}`] : []),
    '</diff-comment>',
  ].join('\n');
};

/** A whole block as `formatDiffComment` writes it; an unclosed one is not a comment. */
export const DIFF_COMMENT_BLOCK_RE = /<diff-comment\b[^>]*>\n[\s\S]*?\n<\/diff-comment>/g;

export interface IParsedDiffComment {
  n: number;
  label: string;
  file: string;
  comment: string;
}

/** Reads a sent block back for the timeline: the chip label and the comment, as the composer showed them. */
export const parseDiffCommentBlock = (block: string): IParsedDiffComment | null => {
  const head = block.match(/^<diff-comment\b([^>]*)>\n([\s\S]*)\n<\/diff-comment>$/);
  if (!head) return null;
  const attribute = (name: string) => {
    const value = head[1].match(new RegExp(`\\b${name}="([^"]*)"`))?.[1];
    return value === undefined ? null : unescapeMarkup(value);
  };
  const n = Number(attribute('n'));
  const file = attribute('file');
  if (!Number.isInteger(n) || file === null) return null;
  const body = head[2].split('\n');
  const commentAt = body.findIndex((line) => line.startsWith('comment: '));
  const comment =
    commentAt < 0 ? '' : [body[commentAt].slice('comment: '.length), ...body.slice(commentAt + 1)].join('\n');
  return { n, file, label: labelOf(file, attribute('lines'), attribute('side') === 'old'), comment };
};
