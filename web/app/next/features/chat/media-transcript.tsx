import { useEffect, useState } from 'react';
import { t } from '@/next/i18n';

/** Read the complete saved transcript through the same scoped file URL as the player. */
export default function MediaTranscript({ src }: { src: string }) {
  const [result, setResult] = useState<{ src: string; text: string } | null>(null);
  useEffect(() => {
    const abort = new AbortController();
    fetch(src, { credentials: 'same-origin', signal: abort.signal })
      .then(async (response) => {
        if (!response.ok) return;
        const text = await response.text();
        if (!abort.signal.aborted) setResult({ src, text });
      })
      .catch(() => {});
    return () => abort.abort();
  }, [src]);
  return (
    <section className="hx-media-transcript">
      <a href={src} target="_blank" rel="noopener noreferrer">
        {t('next.providerMedia.transcript')}
      </a>
      {result?.src === src && <p>{result.text}</p>}
    </section>
  );
}
