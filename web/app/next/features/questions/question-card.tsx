// The agent's questions over the field (as in Codex): one card, a step per question with tabs, one
// or several choices, a text preview beside the options, digits 1–9 to pick, and the person's own answer typed in the
// field below. «Answer in chat» folds the card into a one-line bar (a morph of one card) and a click unfolds it.
// Sending waits for the agent: the button turns busy, a failure keeps the choices and offers Retry. Answered on
// another device or in the terminal, or left until its time ran out, the card leaves and the page says so quietly.
import { useEffect, useRef, useState } from 'react';
import type { AnswerItem, Question } from '@/next/features/questions/types';
import useDigitKeys from '@/next/features/questions/use-digit-keys';
import { Button } from '@/next/ui/button';
import Icon from '@/next/ui/icon';
import { PRESENCE, usePresence } from '@/next/ui/presence';
import { toast } from '@/next/ui/toast';
import usePending, { isBusy, PENDING } from '@/next/ui/use-pending';
import { t } from '@/next/i18n';
import '@/next/styles/ui.css';
import '@/next/styles/questions.css';

export const ASK_EXIT_MS = 260;
/** A single choice without a preview moves on by itself after this (as in Codex). */
const AUTO_NEXT_MS = 260;
const MORPH_MS = 560;

interface IQuestionCardProps {
  /** The open question, or the one the card showed with how it ended (the card leaves and says so); null for none. */
  question: Question | null;
  /** This device's id: an answer from another one is announced, not ours. */
  device: string;
  /** The person's own answer in the field, for the current step. */
  ownAnswer: string;
  onAnswer: (questionId: string, answers: AnswerItem[]) => Promise<unknown>;
  /** The card is folded into its bar, so the person writes in the chat. */
  onFold?: (folded: boolean) => void;
  /** Gives the parent what the card's button does, so Enter in the field does the same (see TCardSend). */
  onSendReady?: (send: (() => TCardSend) | null) => void;
  /** The card's button with own words that go as a reply in the chat: the parent sends the field as a message. */
  onWrite?: () => void;
  /** The card took the field's words for a question without options and goes on to the next: the field is free. */
  onTaken?: () => void;
  /** Shows the agent's terminal, where a question the machine cannot answer waits; null where there is none. */
  onOpenTerminal?: (() => void) | null;
}

/**
 * What a press did: answered the card (or moved it on), left the person's own words to the chat — they go as a message,
 * which closes the dialog by «Chat about this» on the machine — or nothing (no answer yet, or the card is busy).
 */
export type TCardSend = 'answered' | 'chat' | 'none';

type TSelection = Readonly<Record<number, readonly number[]>>;
type TWords = Readonly<Record<number, string>>;

/** How a question ended without this page, in words; null for an end the person knows of. */
const endOf = (state: Question['state'] | undefined, device: string): string | null => {
  if (state?.k === 'answered' && state.byDevice !== device) return 'next.ask.answeredElsewhere';
  if (state?.k !== 'closed') return null;
  if (state.reason === 'answered-in-terminal') return 'next.ask.answeredInTerminal';
  return state.reason === 'expired' ? 'next.ask.expired' : null;
};

/** The agent did not take the answer: the question was being answered and asks again. */
const useBounced = (id: string | null, k: string | null) => {
  const [was, setWas] = useState({ id, k, bounced: false });
  if (was.id !== id || was.k !== k)
    setWas({ id, k, bounced: was.id === id && was.k === 'answering' && k === 'open' });
  return was.bounced;
};

/** The card's own state: the step, the choices, folded or not. Reset when another question comes. */
const useAskState = (id: string | null) => {
  const [state, setState] = useState({
    id,
    step: 0,
    prev: 0,
    sel: {} as TSelection,
    words: {} as TWords,
    folded: false,
    /** This page sent an answer: one from another device that did not go through is not this page's to repeat. */
    sent: false,
  });
  if (state.id !== id) setState({ id, step: 0, prev: 0, sel: {}, words: {}, folded: false, sent: false });
  return [state, setState] as const;
};

/** Folding and unfolding animate the two halves' heights in px together, which a grid-rows transition did with a jerk. */
const morph = (root: HTMLElement | null, apply: () => void) => {
  const full = root?.querySelector<HTMLElement>('.hx-ask__full');
  const fold = root?.querySelector<HTMLElement>('.hx-ask__fold');
  if (!full || !fold) {
    apply();
    return;
  }
  full.style.height = `${full.getBoundingClientRect().height}px`;
  fold.style.height = `${fold.getBoundingClientRect().height}px`;
  void full.offsetHeight;
  apply();
  requestAnimationFrame(() =>
    requestAnimationFrame(() => {
      const folded = root?.dataset.min === 'true';
      full.style.height = `${folded ? 0 : (full.firstElementChild?.scrollHeight ?? 0)}px`;
      fold.style.height = `${folded ? (fold.firstElementChild?.scrollHeight ?? 0) : 0}px`;
      setTimeout(() => {
        full.style.height = '';
        fold.style.height = '';
      }, MORPH_MS + 40);
    }),
  );
};

const QuestionCard = ({
  question,
  device,
  ownAnswer,
  onAnswer,
  onFold,
  onSendReady,
  onWrite,
  onTaken,
  onOpenTerminal = null,
}: IQuestionCardProps) => {
  const open = question !== null && (question.state.k === 'open' || question.state.k === 'answering');
  const { value: shown, state: presence } = usePresence(open ? question : null, ASK_EXIT_MS);
  const [ask, setAsk] = useAskState(shown?.id ?? null);
  const send = usePending<'send'>();
  const rootRef = useRef<HTMLDivElement>(null);
  const autoNext = useRef<ReturnType<typeof setTimeout> | null>(null);
  const answeredByChat = question?.state.k === 'answered' ? question.state.byChat : undefined;
  const end = endOf(question?.state, device);
  const endedId = end === null ? null : (question?.id ?? null);
  const bounced = useBounced(question?.id ?? null, question?.state.k ?? null) && ask.sent;

  useEffect(() => () => clearTimeout(autoNext.current ?? undefined), []);

  // Ended somewhere else: the card leaves by itself; a quiet notice says how. The draft in the field stays.
  useEffect(() => {
    if (end !== null && endedId !== null)
      toast(answeredByChat ? t('next.gate.doneByChat', { chat: answeredByChat }) : t(end));
  }, [end, endedId, answeredByChat]);

  const items = shown?.items ?? [];
  const current = items[ask.step];
  const busy = isBusy(send.phase) || shown?.state.k === 'answering';
  const own = ownAnswer.trim();
  const chosen = (index: number) => (ask.sel[index]?.length ?? 0) > 0 || Boolean(ask.words[index]);
  const answered = (index: number) => chosen(index) || (index === ask.step && own.length > 0);
  // A question without options is answered in words and nothing else.
  const inWords = current !== undefined && current.options.length === 0;
  const refused = shown?.state.k === 'open' && shown.state.refused === 'menu-unmatched';
  const last = ask.step === items.length - 1;
  const allAnswered = items.every((_, index) => answered(index));
  const hasPreview = current?.options.some((option) => option.preview) ?? false;
  // Own words that cannot finish the card — another step still has no choice, or the card is folded for the chat — go
  // as a reply in the chat. They used to wander from step to step with «Дальше» and the last press did nothing.
  const ownToChat =
    own.length > 0 &&
    (ask.folded || (!inWords && items.some((_, index) => index !== ask.step && !chosen(index))));
  const needsButton = Boolean(current?.multi) || hasPreview || last || inWords || ownToChat;

  const go = (step: number) => setAsk((state) => ({ ...state, step, prev: state.step }));

  // The choices come as arguments: a pick that sends at once is not in this render's state yet.
  const submit = (sel: TSelection, words: TWords) => {
    if (!shown) return;
    const answers: AnswerItem[] = items.map((_, index) => {
      const choices = [...(sel[index] ?? [])];
      const text = (index === ask.step && own) || words[index];
      return text && choices.length === 0 ? { i: index, choices, text } : { i: index, choices };
    });
    setAsk((state) => ({ ...state, sent: true }));
    send.run('send', () => onAnswer(shown.id, answers));
  };

  const advance = (sel: TSelection, words: TWords = ask.words) => {
    const done = (index: number) => (sel[index]?.length ?? 0) > 0 || Boolean(words[index]);
    const next = items.findIndex((_, index) => index > ask.step && !done(index));
    const left = next >= 0 ? next : items.findIndex((_, index) => !done(index));
    if (left >= 0) go(left);
    else submit(sel, words);
  };

  const pick = (option: number) => {
    if (!current || busy) return;
    const was = ask.sel[ask.step] ?? [];
    let chosen: number[] = [option];
    if (current.multi) chosen = was.includes(option) ? was.filter((o) => o !== option) : [...was, option];
    const sel = { ...ask.sel, [ask.step]: chosen };
    setAsk((state) => ({ ...state, sel }));
    if (!current.multi && !hasPreview && !last) {
      clearTimeout(autoNext.current ?? undefined);
      autoNext.current = setTimeout(() => advance(sel), AUTO_NEXT_MS);
    }
  };

  const fold = (folded: boolean) => {
    morph(rootRef.current, () => setAsk((state) => ({ ...state, folded })));
    onFold?.(folded);
  };

  const pressButton = (): TCardSend => {
    if (busy) return 'none';
    if (ownToChat) return 'chat';
    if (!answered(ask.step)) return 'none';
    if (allAnswered) submit(ask.sel, ask.words);
    else if (inWords && own) {
      const words = { ...ask.words, [ask.step]: own };
      setAsk((state) => ({ ...state, words }));
      onTaken?.();
      advance(ask.sel, words);
    } else advance(ask.sel);
    return 'answered';
  };
  const clickButton = () => {
    if (pressButton() === 'chat') onWrite?.();
  };
  useEffect(() => {
    if (!onSendReady) return undefined;
    onSendReady(open ? pressButton : null);
    return () => onSendReady(null);
  });

  useDigitKeys(open && !ask.folded && !busy, current?.options.length ?? 0, (n) => pick(n - 1));

  if (!shown || !current) return null;

  let hint = t('next.ask.ownHint');
  const words = own || ask.words[ask.step];
  if (words) hint = t('next.ask.ownAnswer', { text: words });
  // The options win over the words, which are not thrown away for it.
  if (own && (ask.sel[ask.step]?.length ?? 0) > 0) hint = t('next.ask.ownKept');
  let nextLabel = allAnswered ? t('next.ask.send') : t('next.ask.next');
  if (ownToChat) nextLabel = t('next.ask.sendToChat');

  return (
    <div
      ref={rootRef}
      className="hx-ask"
      data-question-id={shown.id}
      data-state={presence === PRESENCE.closing ? 'closing' : 'open'}
      data-min={String(ask.folded)}
      data-sending={busy || undefined}
      role="dialog"
      aria-label={t('next.ask.label')}
    >
      <div className="hx-ask__card">
        <div className="hx-ask__inner">
          <div className="hx-ask__fold">
            <div className="hx-ask__foldclip">
              <button
                type="button"
                className="hx-ask-bar"
                tabIndex={ask.folded ? 0 : -1}
                onClick={() => fold(false)}
                title={t('next.ask.unfold')}
              >
                <Icon name="message-square-text" size="sm" />
                <span className="hx-ask-bar__q">{current.question}</span>
                {items.length > 1 && (
                  <span className="hx-ask-bar__count">
                    {t('next.ask.stepOf', { n: ask.step + 1, total: items.length })}
                  </span>
                )}
                <Icon name="chevron-up" size="sm" className="hx-ask-bar__chev" />
              </button>
            </div>
          </div>
          <div className="hx-ask__full">
            <div className="hx-ask__fullclip">
              <div className="hx-ask__head">
                {items.length > 1 && (
                  <div className="hx-ask__tabs" role="tablist">
                    {items.map((item, index) => (
                      <button
                        key={index}
                        type="button"
                        role="tab"
                        className="hx-ask__tab"
                        aria-selected={index === ask.step}
                        aria-current={index === ask.step}
                        data-done={answered(index) || undefined}
                        onClick={() => go(index)}
                      >
                        <Icon name="check" size="sm" />
                        {item.header}
                      </button>
                    ))}
                  </div>
                )}
                {items.length === 1 && (
                  <span className="hx-ask__title">
                    <Icon name="message-square-text" size="sm" />
                    <span>{current.header || t('next.ask.label')}</span>
                  </span>
                )}
                <span className="hx-spacer" />
                <button
                  type="button"
                  className="hx-ask__min"
                  onClick={() => fold(true)}
                  title={t('next.ask.foldTip')}
                >
                  {t('next.ask.inChat')}
                  <Icon name="chevron-down" size="sm" />
                </button>
              </div>
              <div className="hx-ask__panes">
                {items.map((item, index) => {
                  let dir = 'cur';
                  if (index < ask.step) dir = 'prev';
                  if (index > ask.step) dir = 'next';
                  const sel = ask.sel[index] ?? [];
                  const preview = item.options[sel[0] ?? 0]?.preview ?? null;
                  const active = index === ask.step;
                  return (
                    <div
                      key={index}
                      className="hx-ask__pane"
                      data-active={String(active)}
                      data-dir={dir}
                      aria-hidden={!active}
                    >
                      <div className="hx-ask__q">{item.question}</div>
                      <div className="hx-ask__body" data-preview={Boolean(preview) || undefined}>
                        <div className="hx-ask__opts" role={item.multi ? 'group' : 'radiogroup'}>
                          {item.options.map((option, optionIndex) => (
                            <button
                              key={optionIndex}
                              type="button"
                              className="hx-ask__opt"
                              aria-pressed={sel.includes(optionIndex)}
                              data-multi={item.multi || undefined}
                              tabIndex={active ? 0 : -1}
                              onClick={() => pick(optionIndex)}
                            >
                              <span className="hx-ask__key">{optionIndex + 1}</span>
                              <span className="hx-ask__text">
                                <span className="hx-ask__label">{option.label}</span>
                                {option.description && (
                                  <span className="hx-ask__desc">{option.description}</span>
                                )}
                              </span>
                              <span className="hx-ask__mark">
                                <Icon name="check" size="sm" />
                              </span>
                            </button>
                          ))}
                        </div>
                        {preview && <pre className="hx-ask__preview">{preview}</pre>}
                      </div>
                    </div>
                  );
                })}
              </div>
              <div className="hx-ask__foot">
                {refused && (
                  <span className="hx-ask__err" role="alert">
                    <Icon name="square-terminal" size="sm" />
                    {t('next.ask.refused')}
                    {onOpenTerminal && (
                      <button type="button" className="hx-msg-user__act" onClick={onOpenTerminal}>
                        {t('next.gate.openTerminal')}
                      </button>
                    )}
                  </span>
                )}
                {!refused && (send.phase === PENDING.failed || (bounced && !busy)) && (
                  <span className="hx-ask__err" role="alert">
                    <Icon name="circle-alert" size="sm" />
                    {t('next.ask.failed')}
                    <button
                      type="button"
                      className="hx-msg-user__act"
                      onClick={send.phase === PENDING.failed ? send.retry : () => submit(ask.sel, ask.words)}
                    >
                      {t('next.ask.retry')}
                    </button>
                  </span>
                )}
                {!refused && send.phase !== PENDING.failed && (!bounced || busy) && (
                  <span className="hx-ask__hint">
                    {send.phase === PENDING.slow ? t('next.ask.slow') : hint}
                  </span>
                )}
                <span className="hx-spacer" />
                {ask.step > 0 && (
                  <Button size="sm" variant="ghost" disabled={busy} onClick={() => go(ask.step - 1)}>
                    {t('next.ask.back')}
                  </Button>
                )}
                {needsButton && (
                  <Button
                    size="sm"
                    variant="primary"
                    busy={busy}
                    disabled={!answered(ask.step)}
                    onClick={clickButton}
                  >
                    {nextLabel}
                  </Button>
                )}
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
};

export default QuestionCard;
