// A context block in the feed (features/chat/handoff.ts): «Контекст из «Контракт v2»» with how it came (an excerpt
// or the agent's note), the text folded under it, and a link back to the chat it came from while that is here. Where the
// agent reads the chat itself (a link, a change of agent in place) there is no text to show: only the paths and ids it
// was given.
import { memo, useContext, useState, type ReactNode } from 'react';
import Md from '@/next/features/chat/md';
import {
  BLOCK_KIND,
  BLOCK_MODE,
  ChatLinks,
  type IContextBlock,
  type TBlockKind,
} from '@/next/features/chat/handoff';
import Icon from '@/next/ui/icon';
import { t } from '@/next/i18n';
import '@/next/styles/handoff.css';

/** A text longer than this many lines or characters starts folded. */
const FOLD_LINES = 10;
const FOLD_CHARS = 900;

const TITLE: Record<TBlockKind, string> = {
  [BLOCK_KIND.handoff]: 'next.handoff.card.handoff',
  [BLOCK_KIND.fork]: 'next.handoff.card.fork',
  [BLOCK_KIND.result]: 'next.handoff.card.result',
  [BLOCK_KIND.switch]: 'next.handoff.card.switch',
} as const;

const ICON: Record<TBlockKind, string> = {
  [BLOCK_KIND.handoff]: 'arrow-left-right',
  [BLOCK_KIND.fork]: 'git-fork',
  [BLOCK_KIND.result]: 'git-merge',
  [BLOCK_KIND.switch]: 'arrow-left-right',
} as const;

const MODE_LABEL = {
  [BLOCK_MODE.excerpt]: 'next.handoff.mode.excerpt',
  [BLOCK_MODE.note]: 'next.handoff.mode.note',
  [BLOCK_MODE.history]: 'next.handoff.mode.history',
  [BLOCK_MODE.link]: 'next.handoff.mode.link',
} as const;

/** «Выдержка · Claude · claude-opus-5-5» without the parts the block does not say. A switch names the agent in its title. */
const lineOf = (block: IContextBlock): string =>
  [
    block.mode ? t(MODE_LABEL[block.mode]) : null,
    block.agent && block.kind !== BLOCK_KIND.switch ? t(`next.agent.${block.agent}`) : null,
    block.model,
  ]
    .filter((part): part is string => part !== null && part.length > 0)
    .join(' · ');

export interface IContextCardProps {
  block: IContextBlock;
  /** How far the message got while it goes out (the bubble's own line); absent once it is in the transcript. */
  state?: ReactNode;
}

export const ContextCard = memo(({ block, state }: IContextCardProps) => {
  const links = useContext(ChatLinks);
  const [open, setOpen] = useState(false);
  const long = block.text.split('\n').length > FOLD_LINES || block.text.length > FOLD_CHARS;
  const inPlace = block.kind === BLOCK_KIND.switch;
  const words = !inPlace && block.mode !== BLOCK_MODE.link;
  const agent = block.agent ? t(`next.agent.${block.agent}`) : t('next.handoff.card.otherAgent');
  const title = block.title || t('next.shellData.untitled');
  const line = lineOf(block);
  const canOpen = !inPlace && (links?.has(block.fromId) ?? false);
  return (
    <div className="hx-msg" data-kind="context">
      <div className="hx-hcard" data-kind={block.kind}>
        <div className="hx-hcard__head">
          <Icon name={ICON[block.kind]} size="sm" className="hx-hcard__ic" />
          <span className="hx-hcard__title">{t(TITLE[block.kind], { title, agent })}</span>
          {line && <span className="hx-hcard__line">{line}</span>}
        </div>
        {words && (
          <div className="hx-hcard__body" data-open={open || !long || undefined}>
            <div className="hx-hcard__text">
              <Md md={block.text} paths />
            </div>
          </div>
        )}
        {(words || canOpen) && (
          <div className="hx-hcard__foot">
            {words && long && (
              <button type="button" className="hx-hcard__act" onClick={() => setOpen((value) => !value)}>
                {open ? t('next.message.pastedLess') : t('next.message.pastedMore')}
              </button>
            )}
            <span className="hx-spacer" />
            {canOpen && links && (
              <button type="button" className="hx-hcard__act" onClick={() => links.open(block.fromId)}>
                <Icon name="external-link" size="sm" />
                {t('next.handoff.openSource')}
              </button>
            )}
          </div>
        )}
        {state}
      </div>
    </div>
  );
});
