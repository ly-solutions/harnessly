// The card of a chat our agent delegated, under the turn that started it: «Поручено: <title> · <model>», the chat's
// state as it goes, and the chat opens on a click. Under it, what the subchat (and the chats it delegated) made —
// designs, documents and boards, tasks, merge requests — the feed's live cards, folded until asked.
import { memo, useContext, useMemo, useState } from 'react';
import { subchatOutputs } from '@/next/bindings/inherited-made';
import {
  CHILD_STATE,
  DelegatedChats,
  SubchatsMade,
  WaitingBelow,
  childState,
  startedIn,
  type TChildState,
} from '@/next/features/chat/delegation';
import { OutputList } from '@/next/features/chat/outputs';
import { RunnerWork } from '@/next/features/widgetkit/runner-work';
import type { Conversation } from '@/next/protocol/v2';
import { goTo, ROUTE } from '@/next/routes/routes';
import Icon from '@/next/ui/icon';
import { t } from '@/next/i18n';
import '@/next/styles/delegation.css';

const AGENT_NAME = { claude: 'Claude Code', codex: 'Codex', antigravity: 'Antigravity' } as const;

/** How the state reads: the tone of its dot and words. */
const STATE_TONE: Record<TChildState, 'run' | 'ok' | 'warn' | 'fail' | 'off'> = {
  starting: 'run',
  working: 'run',
  waiting: 'warn',
  done: 'ok',
  stopped: 'off',
  failed: 'fail',
};

/** The model as the card names it: the model's id with its effort, else the agent's name. */
const modelOf = (c: Conversation): string => {
  if (!c.model) return AGENT_NAME[c.provider];
  return c.model.effort ? `${c.model.id} · ${c.model.effort}` : c.model.id;
};

const DelegationHead = memo(({ chat }: { chat: Conversation }) => {
  // A chat further down that waits for the person makes the card wait too, and the click leads there.
  const below = useContext(WaitingBelow).get(chat.id);
  const own = childState(chat);
  const state = below && own !== CHILD_STATE.waiting ? CHILD_STATE.waiting : own;
  const go = below && own !== CHILD_STATE.waiting ? below.id : chat.id;
  return (
    <button
      type="button"
      className="hx-deleg"
      data-tone={STATE_TONE[state]}
      onClick={() => goTo({ kind: ROUTE.chat, id: go })}
    >
      <Icon name="workflow" size="sm" className="hx-deleg__ic" />
      <span className="hx-deleg__text">
        <span className="hx-deleg__label">{t('next.delegation.card')}</span>
        <span className="hx-deleg__title">{chat.title || t('next.delegation.untitled')}</span>
        <span className="hx-deleg__model">{modelOf(chat)}</span>
      </span>
      <span className="hx-deleg__state" role="status">
        <span className="hx-deleg__dot" aria-hidden="true" />
        <span className="hx-deleg__state-text">
          {go !== chat.id && below
            ? t('next.delegation.waitingBelow', { title: below.title || t('next.delegation.untitled') })
            : t(`next.delegation.state.${state}`)}
        </span>
      </span>
      <Icon name="chevron-right" size="sm" className="hx-deleg__go" />
    </button>
  );
});

/** The card with what the subchat made under it: a quiet row «Сделано: N» opens the list and folds it back. */
export const DelegationCard = ({ chat }: { chat: Conversation }) => {
  const made = useContext(SubchatsMade);
  const outputs = useMemo(() => subchatOutputs(made, chat.id), [made, chat.id]);
  const [open, setOpen] = useState(false);
  // The live cards read their services only once the list was first opened; folded again, they stay as they are.
  const [shown, setShown] = useState(false);
  // What the subchat does now, live, and its result in the same place once it is over.
  const work = (
    <RunnerWork machine={chat.machineId} conv={chat.id} area="work" until="Напишу, когда закончит" />
  );
  if (outputs.length === 0)
    return (
      <div className="hx-deleg-item">
        <DelegationHead chat={chat} />
        {work}
      </div>
    );
  return (
    <div className="hx-deleg-item">
      <DelegationHead chat={chat} />
      {work}
      <button
        type="button"
        className="hx-deleg__made"
        aria-expanded={open}
        onClick={() => {
          setShown(true);
          setOpen(!open);
        }}
      >
        <Icon name="chevron-right" size="sm" className="hx-deleg__made-ic" />
        {t('next.delegation.made', { count: outputs.length })}
      </button>
      <div className="hx-deleg__list" data-state={open ? 'open' : 'closed'} inert={!open}>
        <div className="hx-deleg__list-in">{shown && <OutputList outputs={outputs} />}</div>
      </div>
    </div>
  );
};

/** The cards of the chats a turn delegated, from its start to its end. */
const DelegationCards = ({ startedAt, endedAt }: { startedAt: number; endedAt: number | null }) => {
  const chats = startedIn(useContext(DelegatedChats), startedAt, endedAt);
  if (chats.length === 0) return null;
  return (
    <div className="hx-delegs">
      {chats.map((chat) => (
        <DelegationCard key={chat.id} chat={chat} />
      ))}
    </div>
  );
};

export default DelegationCards;
