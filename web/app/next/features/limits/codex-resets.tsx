// «Внеочередные сбросы Codex» beside the Codex limits: whether OpenAI has announced a reset of everybody's limits,
// when it should come or came, the post it is from, whose data it is and when it was checked. The post's words are
// somebody else's and are drawn as plain text; a guess of the site is called a forecast.
import { useNow } from '@/next/features/limits/use-now';
import { span, stamp } from '@/next/features/limits/model';
import {
  NEWS,
  newsOf,
  RESET_KIND,
  type IReset,
  type IResetNews,
  type TNews,
} from '@/next/features/limits/resets';
import { Group } from '@/next/features/settings/rows';
import { t } from '@/next/i18n';
import Icon from '@/next/ui/icon';
import '@/next/styles/codex-resets.css';

const HEAD: Record<TNews, { icon: string; text: () => string }> = {
  [NEWS.announced]: { icon: 'bell-ring', text: () => t('next.resets.announced') },
  [NEWS.happened]: { icon: 'circle-check', text: () => t('next.resets.happened') },
  [NEWS.none]: { icon: 'clock', text: () => t('next.resets.noneAhead') },
  [NEWS.unknown]: { icon: 'circle-question-mark', text: () => t('next.resets.unknown') },
};

const agoOf = (at: number, now: number): string =>
  t('next.resets.ago', { at: stamp(at), span: span(Math.max(60, (now - at) / 1000)) });

/** «Ожидается через 5 ч · 22 дек., 03:00», or that its time was not given or has passed unconfirmed. */
const dueOf = (reset: IReset, now: number): string => {
  if (reset.due === null) return t('next.resets.dueUnknown');
  if (reset.due <= now) return t('next.resets.duePassed', { at: stamp(reset.due) });
  return t('next.resets.due', { span: span((reset.due - now) / 1000), at: stamp(reset.due) });
};

const Link = ({ href, children }: { href: string; children: string }) => (
  <a className="hx-resets__link" href={href} target="_blank" rel="noopener noreferrer nofollow">
    {children}
  </a>
);

/** The post: its words as they are, and the way to it. */
const Post = ({ text, url, link }: { text: string | null; url: string | null; link: string }) =>
  text || url ? (
    <p className="hx-resets__post">
      {text && <q dir="auto">{text}</q>} {url && <Link href={url}>{link}</Link>}
    </p>
  ) : null;

const KindNote = ({ reset }: { reset: IReset }) =>
  reset.kind === RESET_KIND.full ? null : <p>{t(`next.resets.kind.${reset.kind}`)}</p>;

export const CodexResets = ({ news }: { news: IResetNews | null }) => {
  const now = useNow();
  if (!news) return null;
  const state = newsOf(news, now);
  const { announced, last, forecast, source } = news;
  const foot = [
    source && (
      <span key="source">
        {t('next.resets.source')} {source.url ? <Link href={source.url}>{source.name}</Link> : source.name}
      </span>
    ),
    news.checkedAt !== null && (
      <span key="checked">{t('next.resets.checked', { at: stamp(news.checkedAt) })}</span>
    ),
    source && news.failed && <span key="stale">{t('next.resets.stale')}</span>,
  ].filter(Boolean);
  const lastWhen = last && [agoOf(last.at, now), last.observed ? t('next.resets.observed') : null];
  return (
    <Group title={t('next.resets.title')}>
      <div className="hx-resets" data-state={state}>
        <p className="hx-resets__head">
          <Icon name={HEAD[state].icon} size="sm" />
          <b>{HEAD[state].text()}</b>
        </p>
        {announced && (
          <>
            <p>
              {dueOf(announced, now)} · {t('next.resets.announcedAt', { at: stamp(announced.at) })}
            </p>
            <KindNote reset={announced} />
            <Post text={announced.text} url={announced.url} link={t('next.resets.post')} />
          </>
        )}
        {last && lastWhen && (
          <p>
            {state === NEWS.happened
              ? lastWhen.filter(Boolean).join(' · ')
              : t('next.resets.last', { when: lastWhen.filter(Boolean).join(' · ') })}
          </p>
        )}
        {last && !announced && (
          <>
            <KindNote reset={last} />
            <Post text={last.text} url={last.url} link={t('next.resets.post')} />
          </>
        )}
        {forecast && (
          <div className="hx-resets__guess">
            <p>
              {[
                t('next.resets.forecast'),
                forecast.percent === null
                  ? null
                  : t('next.resets.forecastPercent', { percent: Math.round(forecast.percent) }),
                forecast.until === null
                  ? null
                  : t('next.resets.forecastUntil', { at: stamp(forecast.until) }),
              ]
                .filter(Boolean)
                .join(' · ')}
            </p>
            <Post text={forecast.text} url={forecast.url} link={t('next.resets.forecastPost')} />
          </div>
        )}
        {foot.length > 0 && (
          <p className="hx-resets__foot">{foot.flatMap((part, i) => (i > 0 ? [' · ', part] : [part]))}</p>
        )}
      </div>
    </Group>
  );
};

/** The news in one line, for the chat's card of the Codex limits: only an announced reset and one that has just been. */
export const CodexResetLine = ({ news }: { news: IResetNews | null }) => {
  const now = useNow();
  if (!news) return null;
  const state = newsOf(news, now);
  if (state === NEWS.announced && news.announced) {
    return (
      <p className="hx-lim__note">
        {t('next.resets.announced')}: {dueOf(news.announced, now)}
      </p>
    );
  }
  if (state === NEWS.happened && news.last) {
    return (
      <p className="hx-lim__note">
        {t('next.resets.happened')}: {agoOf(news.last.at, now)}
      </p>
    );
  }
  return null;
};
