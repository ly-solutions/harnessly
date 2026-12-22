// The welcome of a first launch: once per browser, on the greeting, when the person has no chat yet and
// «Что нового» is not on screen, a card at the top offers the one-minute introduction (a tour over the real greeting) or the lessons.
// It blocks nothing: the page stays clickable, the card steps aside while the person has a picker or a menu open (on a
// phone it would lie over it and take its taps), and any answer puts it away for good.
import { useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import BuiltInRows from '@/next/features/builtin-apps/builtin-rows';
import { markIntroSeen, type IBuiltInApp } from '@/next/features/builtin-apps/model';
import { doLesson } from '@/next/features/learn/do-lesson';
import { t } from '@/next/i18n';
import { goTo, ROUTE, useRoute } from '@/next/routes/routes';
import { useTour } from '@/next/stores/tour';
import { Button } from '@/next/ui/button';
import Icon from '@/next/ui/icon';
import { usePortalContainer } from '@/next/ui/portal';
import { usePresence } from '@/next/ui/presence';
import '@/next/styles/learn.css';

const SEEN_KEY = 'hx:learn-welcome';
const EXIT_MS = 280;
const SETTLE_MS = 1200;
const TICK_MS = 500;
/** What goes first: «Что нового», and whatever the person opened themselves (the model's picker, a menu, a dialog, the
 *  field's list of commands). A list that is a part of the page, as the tools of an empty pane, is not in the way. */
const AHEAD = '.hx-news, [role="dialog"]:not(.hx-learn-hello), [role="menu"], .hx-composer [role="listbox"]';
/** What is closed but kept on the page, as the machine's card, is inert and does not count. */
const isBusy = () => [...document.querySelectorAll(AHEAD)].some((el) => !el.closest('[inert]'));

const seen = (): boolean => {
  try {
    return window.localStorage.getItem(SEEN_KEY) !== null;
  } catch {
    return true;
  }
};

const markSeen = () => {
  try {
    window.localStorage.setItem(SEEN_KEY, '1');
  } catch {
    // Storage that throws: the card goes for this page.
  }
};

const POINTS = [
  { icon: 'message-square', key: 'p1' },
  { icon: 'palette', key: 'p2' },
  { icon: 'app-window', key: 'p3' },
] as const;

interface ILearnWelcomeProps {
  /** The page is up and the chats are listed: none means a first launch. */
  fresh: boolean;
  /** «Доски» and «Документы» the person has, with their switch; none: the card does not name them. */
  apps?: readonly IBuiltInApp[];
  onSwitchApp?: (app: IBuiltInApp, on: boolean) => Promise<void>;
}

const LearnWelcome = ({ fresh, apps = [], onSwitchApp }: ILearnWelcomeProps) => {
  const container = usePortalContainer();
  const tour = useTour();
  // Only over the greeting: on an open design or chat it would lie over what the person is working with.
  const home = useRoute().kind === ROUTE.home;
  const [due, setDue] = useState(false);
  const [aside, setAside] = useState(false);
  const [closed, setClosed] = useState(false);

  useEffect(() => {
    if (!fresh || seen()) return;
    let timer = 0;
    const wait = () => {
      timer = window.setTimeout(() => (isBusy() ? wait() : setDue(true)), TICK_MS);
    };
    timer = window.setTimeout(wait, SETTLE_MS);
    return () => window.clearTimeout(timer);
  }, [fresh]);

  const waiting = due && !closed && home;
  useEffect(() => {
    if (!waiting) return;
    const timer = window.setInterval(() => setAside(isBusy()), TICK_MS);
    return () => window.clearInterval(timer);
  }, [waiting]);

  const open = waiting && !aside && tour.track === null;
  const { value, state } = usePresence(open ? true : null, EXIT_MS);
  const host = container?.current;
  if (!value || !host) return null;

  const close = () => {
    markSeen();
    // The card named the two apps: «Появились доски и документы» has nothing to add for this person.
    if (apps.length > 0) markIntroSeen();
    setClosed(true);
  };

  return createPortal(
    <section
      className="hx-learn-hello"
      role="dialog"
      aria-labelledby="hx-learn-hello-title"
      data-state={state}
      onKeyDown={(event) => {
        if (event.key === 'Escape') close();
      }}
    >
      <button type="button" className="hx-learn-hello__x" aria-label={t('next.learn.close')} onClick={close}>
        <Icon name="x" size="sm" />
      </button>
      <h2 id="hx-learn-hello-title" className="hx-learn-hello__title">
        {t('next.learn.welcome.title')}
      </h2>
      <p className="hx-learn-hello__text">{t('next.learn.welcome.text')}</p>
      <ul className="hx-learn-hello__list">
        {POINTS.map((p) => (
          <li key={p.key}>
            <span className="hx-learn-hello__ic">
              <Icon name={p.icon} size="sm" />
            </span>
            <span>
              <b>{t(`next.learn.welcome.${p.key}`)}</b>
              <span>{t(`next.learn.welcome.${p.key}.sub`)}</span>
            </span>
          </li>
        ))}
      </ul>
      {apps.length > 0 && onSwitchApp && <BuiltInRows apps={apps} onSwitch={onSwitchApp} />}
      <div className="hx-learn-hello__acts">
        <Button
          variant="ghost"
          size="sm"
          onClick={() => {
            close();
            goTo({ kind: ROUTE.learn });
          }}
        >
          {t('next.learn.welcome.all')}
        </Button>
        <span className="hx-spacer" />
        <Button
          variant="primary"
          size="sm"
          icon="arrow-right"
          onClick={() => {
            close();
            doLesson('welcome');
          }}
        >
          {t('next.learn.welcome.go')}
        </Button>
      </div>
    </section>,
    host,
  );
};

export default LearnWelcome;
