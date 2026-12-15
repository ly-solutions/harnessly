import type { IDotMessage } from './api';

/** Noise without context: the worker judged it 1; it is folded into the digest, not a bubble of its own. */
export const isDigestNoise = (m: IDotMessage): boolean =>
  m.role === 'dot' && m.result?.kind !== 'daily_digest' && m.importance === 1;

const headline = (body: string): string => {
  const line = body.split('\n', 1)[0].replace(/[*_`]/g, '');
  const sentence = /^(.{1,140}?[.!?])(\s|$)/u.exec(line)?.[1] ?? line;
  return sentence.length > 140 ? `${sentence.slice(0, 139)}…` : sentence;
};

/** «Сводка»: the noise of the feed in one folded line. */
export function DotDigest({ messages }: { messages: IDotMessage[] }) {
  if (!messages.length) return null;
  return (
    <details className="hx-dot__digest">
      <summary>
        Сводка: {messages.length}{' '}
        {messages.length === 1 ? 'мелочь' : messages.length < 5 ? 'мелочи' : 'мелочей'} без действий
      </summary>
      <ul>
        {messages.map((m) => (
          <li key={m.id}>{headline(m.body)}</li>
        ))}
      </ul>
    </details>
  );
}
