// What a page sends when the person changes one of the runtime's settings: the machine's settings of now with that one
// change. The page may have been open for hours, and since the settings follow the person to all their machines, an old
// value sent along with the change would go to all of them as if it had been chosen.
import type { DelegationSettings, RuntimeSettings } from '@/next/protocol/v2';

const changedIn = (
  was: DelegationSettings | undefined,
  next: DelegationSettings,
): Partial<DelegationSettings> =>
  Object.fromEntries(
    Object.entries(next).filter(([key, value]) => was?.[key as keyof DelegationSettings] !== value),
  );

/** `fresh` is what the machine has now, `shown` what the page showed when the person changed `patch`. */
export const overlaid = (
  fresh: RuntimeSettings,
  shown: RuntimeSettings,
  patch: Partial<RuntimeSettings>,
): RuntimeSettings => {
  const next = { ...fresh, ...patch };
  if (patch.delegation && fresh.delegation)
    next.delegation = { ...fresh.delegation, ...changedIn(shown.delegation, patch.delegation) };
  return next;
};
