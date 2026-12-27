// The way out when this device's web push does not answer: Settings → Notifications, its Telegram bots.
import { t } from '@/next/i18n';
import { goTo, ROUTE } from '@/next/routes/routes';
import { TELEGRAM_BOTS_ID } from '@/next/stores/push-offer';
import { Button } from '@/next/ui/button';

export const openTelegramBots = () => {
  goTo({ kind: ROUTE.settings, section: 'notifications' });
  // The section draws after the route changes, and its chunk may still load: the bots' part is scrolled to once it is
  // there.
  const until = Date.now() + 5000;
  const look = () => {
    const bots = document.getElementById(TELEGRAM_BOTS_ID);
    if (bots) bots.scrollIntoView({ block: 'start' });
    else if (Date.now() < until) window.setTimeout(look, 60);
  };
  look();
};

const PushTelegramLink = () => (
  <Button size="sm" variant="ghost" onClick={openTelegramBots}>
    {t('next.connectors.push.telegram')}
  </Button>
);

export default PushTelegramLink;
