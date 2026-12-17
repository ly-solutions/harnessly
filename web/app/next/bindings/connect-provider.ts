import type { ConnectProviderId } from '@/next/features/composer/model-picker';
import { goTo, ROUTE } from '@/next/routes/routes';

/** Open the matching provider setup screen in Settings, or the full Providers page for «other». */
export const openConnectProvider = (id: ConnectProviderId): void => {
  switch (id) {
    case 'claude':
      goTo({ kind: ROUTE.settings, section: 'claude' });
      return;
    case 'openai':
      goTo({ kind: ROUTE.settings, section: 'models', item: 'chatgpt' });
      return;
    case 'antigravity':
      goTo({ kind: ROUTE.settings, section: 'antigravity' });
      return;
    case 'kimi':
      goTo({ kind: ROUTE.settings, section: 'models', item: 'add-kimi-code' });
      return;
    case 'qwen':
      goTo({ kind: ROUTE.settings, section: 'models', item: 'add-qwen' });
      return;
    case 'glm':
      goTo({ kind: ROUTE.settings, section: 'models', item: 'add-glm' });
      return;
    case 'deepseek':
      goTo({ kind: ROUTE.settings, section: 'models', item: 'add-deepseek' });
      return;
    case 'other':
      goTo({ kind: ROUTE.settings, section: 'models' });
  }
};
