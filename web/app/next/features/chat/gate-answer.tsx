// A permission or a question of a delegated chat answered by the chat above it, in the feed's quiet event line: «Чат
// «Релиз» разрешил один раз: $ make». The person reads here who allowed what, long after the card is gone.
import type { GateAnswer } from '@/next/protocol/v2';
import Icon, { type TIconName } from '@/next/ui/icon';
import { t } from '@/next/i18n';
import '@/next/styles/chat.css';

export interface IGateAnswerProps {
  answer: GateAnswer;
}

const ICONS: Readonly<Record<GateAnswer['decision'], TIconName>> = {
  allow: 'circle-check',
  deny: 'ban',
  pick: 'workflow',
};

const GateAnswerRow = ({ answer }: IGateAnswerProps) => {
  const what = answer.what ?? answer.tool ?? '';
  return (
    <div className="hx-modelswitch hx-gateanswer" data-decision={answer.decision} role="status">
      <Icon name={ICONS[answer.decision]} size="sm" className="hx-modelswitch__ic" />
      <span className="hx-modelswitch__text">
        <span className={what ? 'hx-modelswitch__label' : undefined}>
          {t(`next.gate.byChat.${answer.decision}`, { chat: answer.byTitle || answer.by })}
        </span>
        {what && (
          <span className="hx-modelswitch__models hx-gateanswer__what" title={what}>
            {what}
          </span>
        )}
        {answer.reason && (
          <span className="hx-modelswitch__effort hx-gateanswer__what" title={answer.reason}>
            {answer.reason}
          </span>
        )}
      </span>
    </div>
  );
};

export default GateAnswerRow;
