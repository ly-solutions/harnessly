// The agent's text in the feed. Markdown arrives in its own chunk; until it does, the same text shows as plain
// paragraphs in the same box, so nothing jumps or spins while it loads. The pictures the text names stand under it.
import { lazy, memo, Suspense, useContext } from 'react';
import { BigPictures, PictureCards, useNamedPictures, withoutPaths } from '@/next/features/chat/pictures';

type MarkdownModule = typeof import('@/next/features/chat/markdown');
let loading: Promise<MarkdownModule> | undefined;
let loaded: MarkdownModule | undefined;
const load = () => {
  loading ??= import('@/next/features/chat/markdown').then(
    (module) => {
      loaded = module;
      return module;
    },
    (error: unknown) => {
      loading = undefined;
      throw error;
    },
  );
  return loading;
};
const LazyMarkdown = lazy(load);

/** A speculative load must not fail the chat or keep a rejected promise. */
export const warmMarkdown = () => {
  if (!loaded && !loading) void load().catch(() => undefined);
};

const Plain = ({ md }: { md: string }) => (
  <div className="hx-md" data-plain="true">
    {md.split(/\n{2,}/).map((part, index) => (
      <p key={index}>{part}</p>
    ))}
  </div>
);

/** `paths`: paths in inline code open as files, for another agent's report. A picture's path is not repeated above it. */
const Md = ({
  md,
  paths = false,
  streaming = false,
}: {
  md: string;
  paths?: boolean;
  streaming?: boolean;
}) => {
  const pictures = useNamedPictures(md);
  const big = useContext(BigPictures);
  const text = pictures.named.length > 0 ? withoutPaths(md, pictures.named) : md;
  // A preloaded renderer is already synchronous. Don't flash a plain fallback
  // just to wait for React.lazy to unwrap an already resolved promise.
  const Markdown = loaded?.default ?? LazyMarkdown;
  return (
    <>
      <Suspense fallback={<Plain md={text} />}>
        <Markdown md={text} paths={paths} streaming={streaming} />
      </Suspense>
      <PictureCards pictures={pictures.named} srcOf={pictures.srcOf} big={big} />
    </>
  );
};

export default memo(Md);
