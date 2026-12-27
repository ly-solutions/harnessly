// The agent's markdown (lazy chunk with react-markdown and remark-gfm, spec §6): paragraphs, lists, headings, code
// with a copy button, tables, and references turned into chips in place. Raw HTML is never rendered; a ```mermaid fence is
// drawn as a diagram and an ```html fence is shown in a sandboxed frame (html-doc.ts).
import type { Parent, PhrasingContent, Root, RootContent, Text } from 'mdast';
import { useContext, useEffect, useState, type ReactElement, type ReactNode } from 'react';
import renderTree, { type Components } from 'react-markdown';
import remarkGfm from 'remark-gfm';
import HtmlBlock from '@/next/features/chat/html-block';
import { AnswerText } from '@/next/features/chat/mockup-to-design';
import { cardKindOf, cardSlugOf, LoneLink } from '@/next/features/chat/link-card';
import { useLinkCardMeta } from '@/next/features/chat/link-card-meta';
import { isBareAddress, slugWords } from '@/next/features/chat/link-name';
import { AppLinkParagraph } from '@/next/features/app-views/link-card';
import MermaidBlock from '@/next/features/chat/mermaid-block';
import { changeLinkLabel, chatIdOfHref, docOfCode, splitRefs } from '@/next/features/chat/refs';
import RefChip, { RefContext } from '@/next/features/chat/ref-chip';
import { fileNameOf, isReportPath } from '@/next/features/chat/report-paths';
import type { RefKind } from '@/next/features/chat/types';
import Icon from '@/next/ui/icon';
import { t } from '@/next/i18n';
import { writeClipboard } from '@/next/core/clipboard';

const REF_TAG = 'hx-ref';

/** A remark step: plain text outside code and links splits into text and reference nodes. */
const remarkRefs = () => (tree: Root) => {
  const walk = (node: Parent) => {
    const next: RootContent[] = [];
    const children = node.children as RootContent[];
    for (const child of children) {
      if (child.type === 'inlineCode') {
        const parts = splitRefs(child.value);
        const ref = parts[0];
        if (parts.length === 1 && ref && 'ref' in ref && (ref.ref === 'task' || ref.ref === 'mr')) {
          next.push({
            type: 'text',
            value: ref.label,
            data: { hName: REF_TAG, hProperties: { dataKind: ref.ref, dataLabel: ref.label } },
          } as Text);
          continue;
        }
        if (/^https?:\/\/[^\s<>`]+$/i.test(child.value) && URL.canParse(child.value)) {
          next.push({ type: 'link', url: child.value, children: [{ type: 'text', value: child.value }] });
          continue;
        }
      }
      if (child.type === 'text') {
        for (const part of splitRefs((child as Text).value)) {
          if ('text' in part) next.push({ type: 'text', value: part.text });
          else
            next.push({
              type: 'text',
              value: part.label,
              data: {
                hName: REF_TAG,
                hProperties: { dataKind: part.ref, dataLabel: part.label },
              },
            } as Text);
        }
        continue;
      }
      if ('children' in child && child.type !== 'link' && child.type !== 'linkReference')
        walk(child as Parent);
      next.push(child);
    }
    (node as Parent & { children: RootContent[] }).children = next as PhrasingContent[];
  };
  walk(tree);
};

const CODE_FOLD_LINES = 14;

const CodeBlock = ({ lang, text }: { lang: string; text: string }) => {
  const lines = text.replace(/\n$/, '').split('\n');
  const long = lines.length > CODE_FOLD_LINES;
  const [open, setOpen] = useState(!long);
  const [copied, setCopied] = useState(0);
  useEffect(() => {
    if (!copied) return;
    const timer = window.setTimeout(() => setCopied(0), 1600);
    return () => window.clearTimeout(timer);
  }, [copied]);
  const copy = () => {
    void writeClipboard(text).then(() => setCopied((count) => count + 1));
  };
  const shown = open ? lines : lines.slice(0, CODE_FOLD_LINES);
  const word = copied ? t('next.code.copied') : t('next.code.copy');
  return (
    <div className="hx-code" data-collapsed={long ? String(!open) : undefined}>
      <div className="hx-code__head">
        <span className="hx-code__lang">{lang || t('next.code.text')}</span>
        <span className="hx-spacer" />
        <button
          type="button"
          className="hx-code__copy hx-tipped"
          data-copied={copied > 0 || undefined}
          aria-label={word}
          onClick={copy}
        >
          <Icon name={copied ? 'check' : 'copy'} size="sm" />
          <span className="hx-code__copy-text">{word}</span>
          <span className="hx-tip" data-pos="below" data-align="end" aria-hidden="true">
            {word}
          </span>
        </button>
      </div>
      <div className="hx-code__body">
        {shown.map((line, index) => (
          <div key={index} className="hx-code__line">
            <span className="hx-code__ln">{index + 1}</span>
            <span>{line}</span>
          </div>
        ))}
      </div>
      {long && (
        <button type="button" className="hx-code__more" onClick={() => setOpen((value) => !value)}>
          <Icon name="chevron-down" size="sm" />
          {open ? t('next.code.less') : t('next.code.more', { n: lines.length - CODE_FOLD_LINES })}
        </button>
      )}
    </div>
  );
};

const textOf = (node: ReactNode): string => {
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(textOf).join('');
  return '';
};

// Inline code: the path of a Markdown file the conversation touched opens like the document's card; any other code stays code.
const InlineCode = ({ children }: { children?: ReactNode }) => {
  const { docs } = useContext(RefContext);
  const text = textOf(children);
  const doc = docOfCode(text, docs);
  if (doc) return <RefChip kind="file" label={doc} text={text} />;
  return <code className="hx-md__code">{children}</code>;
};

// A bare address of our document or board: the chip says its name (the hub's card), and the slug as words until that
// arrives. It opens as any link of the chip does.
const NamedLink = ({ href, slug }: { href: string; slug: string }) => {
  const meta = useLinkCardMeta(slug);
  return <RefChip kind="link" label={href} href={href} text={meta?.title ?? slugWords(slug)} />;
};

// A path in the text is a chip with the file's name; the whole path is its hint.
const PathRef = ({ kind, label }: { kind: RefKind; label: string }) =>
  kind === 'file' ? (
    <RefChip kind={kind} label={label} text={fileNameOf(label)} hint={label} />
  ) : (
    <RefChip kind={kind} label={label} />
  );

const components = {
  [REF_TAG]: (props: { 'data-kind'?: RefKind; 'data-label'?: string }) => (
    <PathRef kind={props['data-kind'] ?? 'file'} label={props['data-label'] ?? ''} />
  ),
  // A link to a merge request, a pull request or a commit is its chip, which opens it with the diff in the pane.
  a: ({ href, children }) => {
    const text = textOf(children);
    // A link to a chat (`[title](tab-…)`) opens that chat, as its row in the sidebar does.
    const chat = href ? chatIdOfHref(href, window.location.origin) : null;
    if (chat)
      return (
        <RefChip
          kind="chat"
          label={chat}
          href={href ?? null}
          text={text && text !== href ? text : undefined}
        />
      );
    const change = href ? changeLinkLabel(href) : null;
    if (change)
      return (
        <RefChip
          kind="mr"
          label={href ?? ''}
          href={href ?? null}
          text={text && text !== href ? text : change}
        />
      );
    // Markdown destinations that name a file use the same project-scoped reader as file chips in plain text.
    // A bare filename has no slash, so check it as a path relative to the chat's folder too.
    if (href && (isReportPath(href) || isReportPath(`./${href}`)))
      return <RefChip kind="file" label={href} text={text || fileNameOf(href)} hint={href} />;
    const slug = href && isBareAddress(text, href) ? cardSlugOf(href) : null;
    if (href && slug) return <NamedLink href={href} slug={slug} />;
    return <RefChip kind="link" label={href ?? ''} href={href ?? null} text={text || href || ''} />;
  },
  pre: ({ node }) => {
    const code = node?.children[0];
    const className = code && 'properties' in code ? String(code.properties.className ?? '') : '';
    const lang = /language-([\w+-]+)/.exec(className)?.[1] ?? '';
    const value =
      code && 'children' in code ? code.children.map((c) => ('value' in c ? c.value : '')).join('') : '';
    if (lang === 'mermaid')
      return <MermaidBlock source={value} fallback={<CodeBlock lang={lang} text={value} />} />;
    if (lang === 'html') return <HtmlBlock source={value} />;
    return <CodeBlock lang={lang} text={value} />;
  },
  // A link to our own document or board, alone in its paragraph, is a card.
  p: ({ node, children }) => {
    const only = node?.children.filter((c) => c.type !== 'text' || c.value.trim() !== '');
    const link = only?.length === 1 && only[0].type === 'element' && only[0].tagName === 'a' ? only[0] : null;
    const href = link ? String(link.properties.href ?? '') : '';
    const kind = href ? cardKindOf(href) : null;
    if (kind) {
      const text = link?.children.map((c) => ('value' in c ? c.value : '')).join('') ?? '';
      return (
        <LoneLink kind={kind} href={href} text={text}>
          {children}
        </LoneLink>
      );
    }
    // Any other https link alone in its paragraph may be one an app on in the chat shows a card for.
    if (href.startsWith('https://')) return <AppLinkParagraph href={href}>{children}</AppLinkParagraph>;
    return <p>{children}</p>;
  },
  code: ({ children }) => <InlineCode>{children}</InlineCode>,
  table: ({ children }) => (
    <div className="hx-md__table">
      <table>{children}</table>
    </div>
  ),
  img: () => null,
} as Components;

// A path in inline code (`/home/…/review.md`, `web/app/x.ts:12`): another agent's report names its files this way, and
// there the path opens like a chip. The agent's own text keeps its code as code.
// The chip says the file's name; the whole path is its hint.
const withPaths = {
  ...components,
  code: ({ children }) => {
    const text = textOf(children);
    if (isReportPath(text)) return <RefChip kind="file" label={text} text={fileNameOf(text)} hint={text} />;
    return <code className="hx-md__code">{children}</code>;
  },
} as Components;

// Parsing is the costly part of a turn: GFM (tables, strikethrough, task lists, autolinks) runs only when the text has
// a hint of it, and the result of a text is kept, so a turn that scrolls back into a long feed does not parse again.
const GFM_HINT = /\||~~|\[[ xX]\]|https?:\/\/|www\./;
const WITH_GFM = [remarkGfm, remarkRefs];
const PLAIN = [remarkRefs];
// the texts of a few long chats (answers, messages, the steps' texts) are thousands: 400 kept in the order they
// came made two long chats push each other out, and every switch between them parsed the whole feed again (~130 ms at
// CPU ×4). The last used stay (a hit goes to the end).
const KEPT = 3000;
// Cap the retained text as well. A streamed report can otherwise leave
// thousands of successively longer trees alive after a conversation switch.
const CHAR_BUDGET = 4_000_000;
let retainedChars = 0;
const parsed = new Map<string, ReactElement>();

const parse = (md: string, paths: boolean) =>
  renderTree({
    children: md,
    remarkPlugins: GFM_HINT.test(md) ? WITH_GFM : PLAIN,
    components: paths ? withPaths : components,
    skipHtml: true,
  });

const render = (md: string, paths: boolean): ReactElement => {
  const keyOf = paths ? `paths:${md}` : `text:${md}`;
  const kept = parsed.get(keyOf);
  if (kept) {
    parsed.delete(keyOf);
    parsed.set(keyOf, kept);
    return kept;
  }
  const tree = parse(md, paths);
  if (keyOf.length > CHAR_BUDGET) return tree;
  while (parsed.size >= KEPT || retainedChars + keyOf.length > CHAR_BUDGET) {
    const oldest = parsed.keys().next().value;
    if (oldest === undefined) break;
    parsed.delete(oldest);
    retainedChars -= oldest.length;
  }
  retainedChars += keyOf.length;
  parsed.set(keyOf, tree);
  return tree;
};

/** A page of the documentation (/help) drawn by the same components: its links are the page's to take, its headings carry ids. */
export interface IGuideLinks {
  /** What a link of the page becomes: a link inside the section, an outside one, or plain text. */
  link: (href: string, children: ReactNode) => ReactNode;
  /** The id of a heading, so `#anchor` links reach it. */
  headingId: (text: string) => string;
  /** A picture of the page (a chat shows none): the page says where it comes from. */
  image?: (src: string, alt: string) => ReactNode;
}

const heading = (Tag: 'h1' | 'h2' | 'h3' | 'h4', guide: IGuideLinks) => {
  const Heading = ({ children }: { children?: ReactNode }) => (
    <Tag id={guide.headingId(textOf(children))}>{children}</Tag>
  );
  return Heading;
};

const guideComponents = (guide: IGuideLinks): Components =>
  ({
    ...components,
    a: ({ href, children }) => guide.link(href ?? '', children),
    img: ({ src, alt }) => (guide.image && typeof src === 'string' ? guide.image(src, alt ?? '') : null),
    h1: heading('h1', guide),
    h2: heading('h2', guide),
    h3: heading('h3', guide),
    h4: heading('h4', guide),
  }) as Components;

interface IMarkdownProps {
  streaming?: boolean;
  md: string;
  /** Paths in inline code open as files (another agent's report). */
  paths?: boolean;
  /** The documentation's page: its links and headings are its own, and the result is not kept. */
  guide?: IGuideLinks;
}

const manyParagraphs = (text: string) => {
  const separators = /\n{2,}/g;
  for (let count = 0; count < 32; count++) if (!separators.test(text)) return false;
  return true;
};

const Markdown = ({ md, paths = false, guide, streaming = false }: IMarkdownProps) => {
  if (guide)
    return (
      <div className="hx-md">
        {renderTree({
          children: md,
          remarkPlugins: WITH_GFM,
          components: guideComponents(guide),
          skipHtml: true,
        })}
      </div>
    );
  // Intermediate versions belong to this mounted row, not the shared history cache.
  const tree = streaming ? parse(md, paths) : render(md, paths);
  // An ```html card names its mockup by the answer's first line when the page has no heading.
  return (
    <div className="hx-md" data-long={md.length > 2000 && manyParagraphs(md) ? true : undefined}>
      {md.includes('```html') ? <AnswerText value={md}>{tree}</AnswerText> : tree}
    </div>
  );
};

export default Markdown;
