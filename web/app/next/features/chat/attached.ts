// The places a message points at (a design, a document, a board, a file of the project, a merge request, a task) as
// the runtime writes them under the person's words (internal/attach): one `<attached>` block at the end of the text, a
// line per place led by `<ref kind=".." id=".." title=".."/>`. The page never shows the block: it reads it back into
// chips, the words stay the person's own.
import { REF_KINDS, type AttachmentRef, type MessageRef, type RefKind } from '@/next/protocol/v2';

/** A block anywhere in the text: at its end as the runtime writes it, or inside a wrapper the agent's CLI put round the
 *  whole message (a dictated text comes back as `<pasted_content>`), or several of a message that was a queue of them. */
const BLOCK_RE = /(?:^|\n+)[ \t]*<attached>\n([\s\S]*?)\n<\/attached>[ \t]*(?=\n|$)/g;
const blocksOf = (text: string): string[] => [...text.matchAll(BLOCK_RE)].map((m) => m[1]);
const REF_RE = /^<ref kind="([a-z]+)" id="([^"]*)" title="([^"]*)"\/>/;
/** A file the person uploaded with the message (attach.UploadItem): a file of the bubble, not a place. */
const UPLOAD_RE = /^<ref kind="upload" id="([^"]*)" title="([^"]*)"\/>/;

const unescape = (s: string): string =>
  s.replace(/&(quot|lt|gt|amp);/g, (_, name: string) => {
    if (name === 'quot') return '"';
    if (name === 'lt') return '<';
    if (name === 'gt') return '>';
    return '&';
  });

const isRefKind = (kind: string): kind is RefKind => (REF_KINDS as readonly string[]).includes(kind);

export interface IAttachedRead {
  /** The person's words without the block. */
  text: string;
  /** The places the block names, in order; empty when there is none. */
  refs: MessageRef[];
}

const NONE: MessageRef[] = [];

/**
 * The paragraph Harnessly Desktop put under a prompt before the machines took its device aside (send.desktop):
 * «[Harnessly Desktop · Local browser. …]». It was the agent's, never the person's words; old messages still carry it.
 */
const DESKTOP_HINT_RE = /(?:^|\n+)[ \t]*\[Harnessly Desktop · [^\]\n]*\][ \t]*(?=\n|$)/g;

/** The words of a message without the desktop's paragraph of an older prompt. */
export const withoutDesktopHint = (text: string): string =>
  text.includes('[Harnessly Desktop · ') ? text.replace(DESKTOP_HINT_RE, '').trimEnd() : text;

/** The words and the places of a text the runtime wrote; a text without the block is the words alone. */
export const readAttached = (raw: string): IAttachedRead => {
  const text = withoutDesktopHint(raw);
  const blocks = blocksOf(text);
  if (blocks.length === 0) return { text, refs: NONE };
  const refs = blocks
    .join('\n')
    .split('\n')
    .flatMap((line): MessageRef[] => {
      const tag = REF_RE.exec(line);
      if (!tag || !isRefKind(tag[1])) return [];
      const kind = tag[1];
      const id = unescape(tag[2]);
      // The line's own words are the agent's; the id is where the page opens it again (a design has no target).
      return [{ kind, id, title: unescape(tag[3]), target: kind === 'design' ? '' : id }];
    });
  return {
    text: text
      .replace(BLOCK_RE, '')
      .replace(/\n{3,}/g, '\n\n')
      .trim(),
    refs,
  };
};

/**
 * The files of a message: its own attachments and the uploads its block names. A message read back from the transcript
 * has no attachments of its own, and its files stay in the bubble by the block.
 */
export const filesOf = (text: string, own: readonly AttachmentRef[]): AttachmentRef[] => {
  const blocks = blocksOf(text);
  if (blocks.length === 0) return [...own];
  const named = blocks
    .join('\n')
    .split('\n')
    .flatMap((line): AttachmentRef[] => {
      const tag = UPLOAD_RE.exec(line);
      if (!tag) return [];
      const id = unescape(tag[1]);
      if (own.some((file) => file.id === id)) return [];
      return [{ id, name: unescape(tag[2]), kind: 'file', mime: 'application/octet-stream' }];
    });
  return [...own, ...named];
};

/**
 * What a bubble or a queued row shows: the words without the block, and the chips — the message's own references
 * while the runtime has not written the block yet, the block's once it has.
 */
export const attachedOf = (text: string, refs: readonly MessageRef[] | undefined): IAttachedRead => {
  const read = readAttached(text);
  if (read.refs.length > 0 || !refs || refs.length === 0) return read;
  return { text: read.text, refs: [...refs] };
};

/** The icon of a place's chip. */
export const REF_ICON: Record<RefKind, string> = {
  design: 'palette',
  doc: 'file-text',
  board: 'presentation',
  file: 'file-code',
  mr: 'git-pull-request',
  task: 'list-checks',
  chat: 'message-square',
} as const;

/** The key that tells one place from another in a field. */
export const refKey = (ref: Pick<MessageRef, 'kind' | 'id'>): string => `${ref.kind}:${ref.id}`;
