// While a rollout is under way the product's name carries a turning mark, like the offline one: the top pill can be
// swiped away (features/rollout/rollout-banner.tsx) and the person still sees that the update goes on.
import { t } from '@/next/i18n';
import OfflineMark from '@/next/ui/offline-mark';
import { ROLLOUT, useRollout } from '@/next/features/rollout/rollout';

const RolloutMark = () =>
  useRollout() === ROLLOUT.active ? (
    <OfflineMark label={t('next.rollout.active')} tone="chip" icon="loader-circle" spin />
  ) : null;

export default RolloutMark;
