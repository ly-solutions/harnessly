// The «Можно следить» card of the feed on made-up data, for the eye and for screenshots: ?dev=watchcard.
// ?theme=light|dark the look; ?state=custom the card with the person's long item and Metis' answer under it.
// Never part of a production path.
import '@/next/styles/tokens.css';
import '@/next/styles/base.css';
import '@/next/styles/shell.css';
import '@/next/styles/ui.css';
import '@/next/styles/icons.css';
import '@/next/features/dot/dot.css';

import { useEffect } from 'react';
import { useRouter } from '@/platform/router';
import { pinLocale } from '@/next/i18n';
import { WatchResult } from '@/next/features/dot/watch-result';
import type { IDotResult } from '@/next/features/dot/api';

const LONG =
  'Хочу еженедельный дайджест в понедельник вечером и пятницу утром по финансовым, техническим и т. д. показателям Тиксли, для бизнес-руководителя, не технический, качественный — на что обратить внимание';

const WatchCardGallery = () => {
  const { query } = useRouter();
  const theme = query.theme === 'dark' ? 'dark' : 'light';
  pinLocale('ru');
  useEffect(() => {
    const root = document.documentElement;
    root.dataset.theme = theme;
    root.classList.toggle('dark', theme === 'dark');
    root.style.colorScheme = theme;
  }, [theme]);
  const sent = query.state === 'custom';
  const result: IDotResult = {
    kind: 'watch',
    offer: [
      { id: 'o1', name: 'Алерты PostHog', what: 'Срабатывание порогов метрик' },
      { id: 'o2', name: 'Инциденты Grafana', what: 'Новые инциденты и изменения их состояния' },
    ],
    ask: [
      {
        name: 'Своё',
        kind: 'request',
        question: 'Чего ещё не хватает? Напиши Метису: событие, дайджест или расписание.',
        options: [],
        selections: sent
          ? [
              {
                id: 'c1',
                label: LONG,
                custom: true,
                enabled: true,
                note: 'Метис ответил, смотри ниже в ленте',
              },
            ]
          : [],
      },
    ],
  };
  return (
    <div
      className="hx-root hx-dot"
      style={{ maxWidth: 720, margin: '0 auto', padding: 16, background: 'var(--hx-bg-app)' }}
    >
      <WatchResult
        result={result}
        sources={[]}
        actions={[]}
        onToggle={async () => {}}
        onAccept={async () => {}}
        onChoice={async () => true}
      />
    </div>
  );
};

export default WatchCardGallery;
