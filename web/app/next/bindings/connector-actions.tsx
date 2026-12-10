// The actions outward an agent proposes through a connector (internal/connectors: send a letter, a message, create a
// meeting), for the chat on screen: the card stands over the field of the chat whose agent asked, shows exactly what
// will go and where, and only the person's yes runs it. The list follows the machine while the page is visible.
import { useCallback, useEffect, useState } from 'react';
import { pageText } from '@/next/bindings/outcome';
import { SHORT_POLL_MS, usesHttp1 } from '@/next/core/net/http';
import {
  ANSWER_VERB,
  answerConnectorProposal,
  isConnectorRefusal,
  loadConnectorProposals,
  startProposalSignIn,
  type IConnectorProposal,
  type TAnswerVerb,
} from '@/next/features/connectors/api';
import { McpGlyph } from '@/next/features/connections/glyphs';
import { MESSAGE_TYPE, POPUP_FEATURES, POPUP_NAME } from '@/next/features/connections/mcp-signin';
import { t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';
import { PushOffer } from '@/next/bindings/push-offer';
import { Button } from '@/next/ui/button';
import Icon from '@/next/ui/icon';
import { usePresence } from '@/next/ui/presence';
import '@/next/styles/settings-changes.css';
import '@/next/styles/connectors.css';

/** The card's exit, as long as hx-setask-out in settings-changes.css. */
const CARD_EXIT_MS = 180;
/** A failed wait tries again after this long. */
const RETRY_MS = 5_000;

const NONE: readonly IConnectorProposal[] = [];
const NO_ASKS: Readonly<Record<string, string>> = {};

/** The proposals waiting on a machine, read by revision where the transport can afford held requests. */
const useConnectorProposals = (machine: MachineId) => {
  const [read, setRead] = useState<{
    machine: MachineId;
    list: readonly IConnectorProposal[];
    pushAsk: Readonly<Record<string, string>>;
    pushDevices: number;
  } | null>(null);
  const [nudge, setNudge] = useState(0);
  useEffect(() => {
    const shortPoll = usesHttp1();
    let live = true;
    let running = false;
    let rev = '';
    let timer = 0;
    const step = async () => {
      if (!live || running || document.visibilityState !== 'visible') return;
      window.clearTimeout(timer);
      running = true;
      const res = await loadConnectorProposals(machine, shortPoll ? '' : rev);
      running = false;
      if (!live) return;
      if (!('ok' in res) || isConnectorRefusal(res.value)) {
        timer = window.setTimeout(() => void step(), RETRY_MS);
        return;
      }
      if (rev !== res.value.rev)
        setRead({
          machine,
          list: res.value.proposals,
          pushAsk: res.value.pushAsk,
          pushDevices: res.value.pushDevices,
        });
      rev = res.value.rev;
      if (shortPoll) timer = window.setTimeout(() => void step(), SHORT_POLL_MS);
      else void step();
    };
    const onVisible = () => {
      if (document.visibilityState === 'visible') void step();
    };
    void step();
    document.addEventListener('visibilitychange', onVisible);
    return () => {
      live = false;
      window.clearTimeout(timer);
      document.removeEventListener('visibilitychange', onVisible);
    };
  }, [machine, nudge]);
  const settle = useCallback(
    (id: string) => {
      setRead((was) =>
        was?.machine === machine ? { ...was, list: was.list.filter((p) => p.id !== id) } : was,
      );
      setNudge((n) => n + 1);
    },
    [machine],
  );
  const mine = read?.machine === machine ? read : null;
  return {
    list: mine ? mine.list : NONE,
    pushAsk: mine ? mine.pushAsk : NO_ASKS,
    pushDevices: mine ? mine.pushDevices : -1,
    settle,
  };
};

interface ICardProps {
  machine: MachineId;
  proposal: IConnectorProposal;
  closing: boolean;
  onAnswer: (proposal: IConnectorProposal, verb: TAnswerVerb, trust: boolean) => Promise<string | null>;
  onSettled: (id: string) => void;
}

const oauthButtonLabel = (provider: string): string => {
  if (provider === 'google') return t('next.connections.svc.signInGoogle');
  if (provider === 'yandex') return t('next.connections.svc.signInYandex');
  return t('next.connections.mcp.signIn');
};

const ConnectorActionCard = ({ machine, proposal, closing, onAnswer, onSettled }: ICardProps) => {
  const [busy, setBusy] = useState<TAnswerVerb | 'oauth' | null>(null);
  const [failure, setFailure] = useState<string | null>(null);
  const [trust, setTrust] = useState(false);
  const [oauthFlow, setOauthFlow] = useState<{ authUrl: string; serverId: string } | null>(null);

  useEffect(() => {
    if (oauthFlow === null) return;
    const onMessage = (ev: MessageEvent) => {
      if (ev.origin !== window.location.origin) return;
      const d = ev.data;
      if (typeof d !== 'object' || d === null) return;
      const msg = d as Record<string, unknown>;
      if (msg.type !== MESSAGE_TYPE || msg.id !== oauthFlow.serverId) return;
      if (msg.ok === true) {
        setOauthFlow(null);
        setBusy(null);
        onSettled(proposal.id);
      } else {
        setOauthFlow(null);
        setBusy(null);
        setFailure(
          typeof msg.reason === 'string' && msg.reason !== ''
            ? msg.reason
            : t('next.connections.mcp.signInFailed'),
        );
      }
    };
    window.addEventListener('message', onMessage);
    return () => window.removeEventListener('message', onMessage);
  }, [oauthFlow, onSettled, proposal.id]);

  const answer = async (verb: TAnswerVerb) => {
    if (busy !== null) return;
    setBusy(verb);
    setFailure(null);
    const refused = await onAnswer(proposal, verb, trust);
    setBusy(null);
    setFailure(refused);
  };

  const startOAuth = async () => {
    if (busy !== null) return;
    // Open popup synchronously inside the click handler so browsers do not block it.
    let popup: Window | null = null;
    try {
      popup = window.open('', POPUP_NAME, POPUP_FEATURES);
    } catch {
      popup = null;
    }
    setBusy('oauth');
    setFailure(null);
    const res = await startProposalSignIn(
      machine,
      proposal.id,
      window.location.origin,
      window.location.pathname,
    );
    if (!('ok' in res)) {
      try {
        popup?.close();
      } catch {
        // ignore
      }
      setBusy(null);
      setFailure(pageText(res));
      return;
    }
    if (isConnectorRefusal(res.value)) {
      try {
        popup?.close();
      } catch {
        // ignore
      }
      setBusy(null);
      setFailure(res.value.message || res.value.refused);
      return;
    }
    const { authUrl, serverId } = res.value;
    setOauthFlow({ authUrl, serverId });
    setBusy(null);
    if (popup && !popup.closed) {
      try {
        popup.location.href = authUrl;
        popup.focus();
      } catch {
        // Fallback link is shown in the card below.
      }
    }
  };

  const oauth = proposal.oauth;
  const isTrigger = /триггер|trigger/i.test(proposal.title);
  return (
    <section
      className={oauth ? 'hx-setask hx-cx-oauth' : 'hx-setask'}
      data-state={closing ? 'closing' : undefined}
      aria-label={t(isTrigger ? 'next.connectors.ask.trigger.aria' : 'next.connectors.ask.aria')}
    >
      <div className="hx-setask__text">
        {oauth ? (
          <div className="hx-cx-oauth__head">
            <McpGlyph id={oauth.catalogId} name={oauth.serviceName || proposal.name} size="md" />
            <div className="hx-cx-oauth__meta">
              <span className="hx-setask__lead">
                {oauth.anotherAccountOf !== ''
                  ? t('next.connections.svc.addAccount')
                  : t('next.connectors.ask.lead')}
              </span>
              <strong className="hx-setask__title">{proposal.title}</strong>
            </div>
          </div>
        ) : (
          <>
            <span className="hx-setask__lead">
              {t(isTrigger ? 'next.connectors.ask.trigger.lead' : 'next.connectors.ask.lead')}
            </span>
            <strong className="hx-setask__title">
              {proposal.title} · {proposal.name}
            </strong>
          </>
        )}
        <dl className="hx-cx-args">
          {proposal.args.map((arg) => (
            <div key={arg.name} className="hx-cx-args__row">
              <dt>{arg.name}</dt>
              <dd>{arg.value}</dd>
            </div>
          ))}
        </dl>
        {proposal.why !== '' && <span className="hx-setask__why">{proposal.why}</span>}
        {oauthFlow !== null && (
          <div className="hx-cx-oauth__wait">
            <span>{t('next.connections.mcp.waiting')}</span>
            <a className="hx-cx-oauth__link" href={oauthFlow.authUrl} target="_blank" rel="noreferrer">
              {t('next.connections.mcp.openSignIn')}
              <Icon name="external-link" size="sm" />
            </a>
          </div>
        )}
        {proposal.recipients.length > 0 && (
          <label className="hx-cx-trust">
            <input
              type="checkbox"
              checked={trust}
              disabled={busy !== null}
              onChange={(e) => setTrust(e.currentTarget.checked)}
            />
            <span>{t('next.connectors.ask.trust', { who: proposal.recipients.join(', ') })}</span>
          </label>
        )}
      </div>
      {failure && (
        <p className="hx-setask__fail" role="alert">
          {failure}
        </p>
      )}
      <div className="hx-setask__acts">
        <Button
          size="sm"
          variant="ghost"
          busy={busy === ANSWER_VERB.decline}
          disabled={busy !== null}
          onClick={() => void answer(ANSWER_VERB.decline)}
        >
          {t(isTrigger ? 'next.connectors.ask.trigger.no' : 'next.connectors.ask.no')}
        </Button>
        {oauth ? (
          <Button
            size="sm"
            variant="primary"
            busy={busy === 'oauth'}
            disabled={busy !== null}
            onClick={() => void startOAuth()}
          >
            {oauthButtonLabel(oauth.provider)}
          </Button>
        ) : (
          <Button
            size="sm"
            variant="primary"
            busy={busy === ANSWER_VERB.approve}
            disabled={busy !== null}
            onClick={() => void answer(ANSWER_VERB.approve)}
          >
            {t(isTrigger ? 'next.connectors.ask.trigger.yes' : 'next.connectors.ask.yes')}
          </Button>
        )}
      </div>
    </section>
  );
};

interface IConnectorActionsProps {
  machine: MachineId;
  /** The chat: only what its agent proposed is asked here. */
  conversation: string;
}

export const ConnectorActions = ({ machine, conversation }: IConnectorActionsProps) => {
  const proposals = useConnectorProposals(machine);
  const proposal = proposals.list.find((p) => p.conv === conversation) ?? null;
  const card = usePresence(proposal, CARD_EXIT_MS);

  const onAnswer = async (
    asked: IConnectorProposal,
    verb: TAnswerVerb,
    trust: boolean,
  ): Promise<string | null> => {
    const res = await answerConnectorProposal(machine, asked.id, verb, trust);
    if (!('ok' in res)) return pageText(res);
    if (isConnectorRefusal(res.value)) {
      // Answered elsewhere or out of time: the list read again takes the card away.
      proposals.settle(asked.id);
      return null;
    }
    proposals.settle(asked.id);
    return res.value.state === 'failed' ? res.value.result : null;
  };

  // The offer to turn notifications on: only where the machine sends push at all.
  const asked = proposals.pushAsk[conversation];
  const forSend = proposal !== null && proposals.pushDevices === 0;
  const reason = asked !== undefined ? `ask:${asked}` : forSend ? `send:${proposal.id}` : '';
  const offer =
    proposals.pushDevices < 0 ? null : (
      <PushOffer key={conversation} reason={reason} why={asked ?? ''} forSend={forSend} />
    );

  if (card.value === null) return offer;
  return (
    <>
      {offer}
      <ConnectorActionCard
        key={card.value.id}
        machine={machine}
        proposal={card.value}
        closing={card.state === 'closing'}
        onAnswer={onAnswer}
        onSettled={proposals.settle}
      />
    </>
  );
};
