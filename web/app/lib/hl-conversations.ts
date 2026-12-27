import { t } from '@/lib/i18n';

const WRAPPER_TAG =
  /<\/?(pasted_content|system-reminder|cc-memory|cross-session-message|command-[a-z-]+|local-command-[a-z-]+)[^>]*>/g;

/** Agent titles come from raw prompts: strip transport wrappers and collapse whitespace. */
export const cleanConversationTitle = (title: string): string => {
  const text = title.replace(WRAPPER_TAG, ' ').replace(/\s+/g, ' ').trim();
  return text || t('lib.hlConversations.untitled');
};
