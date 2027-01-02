// The preview of what goes to another chat, editable before it goes: a handoff's context (an excerpt of the
// transcript, or a note the agent writes, chosen on a switch) or a fork's result to merge back. The draft is asked
// of the machine once per kind; what the person typed into it stays while they switch back and forth. Where the chat
// itself can go on with the other agent, that is the first of two places to choose from; there, and for a link, the new
// agent reads the chat by itself, so there is no draft to wait for.
import { useEffect, useRef, useState } from 'react';
import Modal from '@/next/features/shell/modal';
import Segmented from '@/next/ui/segmented';
import { Skeleton } from '@/next/ui/skeleton';
import { HANDOFF_TEXT_MAX, type HandoffDraft, type ModelCarry } from '@/next/protocol/v2';
import { locale, plural, t } from '@/next/i18n';
import '@/next/styles/handoff.css';

export const SHEET_MODE = {
  excerpt: 'excerpt',
  note: 'note',
  result: 'result',
  history: 'history',
  link: 'link',
} as const;
export type TSheetMode = (typeof SHEET_MODE)[keyof typeof SHEET_MODE];
/** The kinds with a draft the machine makes. */
export type TDraftMode = Exclude<TSheetMode, typeof SHEET_MODE.link>;

const PLACE = { here: 'here', new: 'new' } as const;
type TPlace = (typeof PLACE)[keyof typeof PLACE];

/** The chat goes on in place: another agent takes it over, and gets what was said in one of these ways. */
export interface IHandoffHere {
  lead: string;
  modes: readonly ModelCarry[];
  /** Settles once the machine took the change; rejects and leaves the sheet open. */
  onSend: (mode: ModelCarry) => Promise<void>;
}

export type ISheetDraft = HandoffDraft;

export type TDraftOutcome = { ok: true; draft: ISheetDraft } | { ok: false; reason: string };

type TDraftState =
  { k: 'loading' } | { k: 'failed'; reason: string } | { k: 'ready'; draft: ISheetDraft; text: string };

export interface IHandoffSheetProps {
  open: boolean;
  onClose: () => void;
  title: string;
  lead: string;
  /** The kinds of draft to choose from, the first one shown first; one kind shows no switch. */
  modes: readonly TSheetMode[];
  /** This chat as the other place to go on in, offered first; null where it cannot. */
  here?: IHandoffHere | null;
  /** Asks the machine for a draft of the kind. */
  onDraft: (mode: TDraftMode) => Promise<TDraftOutcome>;
  /** Sends approved text, or the opaque artifact id for full history; rejects and leaves the sheet open. */
  onSend: (mode: TSheetMode, text: string, artifactId?: string) => Promise<void>;
  sendLabel: string;
}

const MODE_LABEL: Record<TSheetMode, string> = {
  [SHEET_MODE.excerpt]: 'next.handoff.mode.excerpt',
  [SHEET_MODE.note]: 'next.handoff.mode.note',
  [SHEET_MODE.result]: 'next.handoff.mode.result',
  [SHEET_MODE.history]: 'next.handoff.mode.history',
  [SHEET_MODE.link]: 'next.handoff.mode.link',
} as const;

const MODE_HINT: Record<TSheetMode, string> = {
  [SHEET_MODE.excerpt]: 'next.handoff.hint.excerpt',
  [SHEET_MODE.note]: 'next.handoff.hint.note',
  [SHEET_MODE.result]: 'next.handoff.hint.result',
  [SHEET_MODE.history]: 'next.handoff.hint.history',
  [SHEET_MODE.link]: 'next.handoff.hint.link',
} as const;

/** What the runtime estimates too: about four characters a token. */
const tokensOf = (text: string): number => Math.ceil([...text].length / 4);

/** «≈ 3 200 токенов · 6 ходов» of the text as it stands now. */
const sizeOf = (state: Extract<TDraftState, { k: 'ready' }>): string => {
  if (state.draft.mode === SHEET_MODE.history) {
    return t('next.handoff.historySize', { n: state.draft.artifact.bytes.toLocaleString(locale()) });
  }
  const tokens = state.text === state.draft.text ? state.draft.tokens : tokensOf(state.text);
  const parts = [t('next.handoff.tokens', { n: tokens.toLocaleString(locale()) })];
  if (state.draft.turns > 0) parts.push(plural(state.draft.turns, 'next.handoff.turns'));
  return parts.join(' · ');
};

const readyState = (outcome: Extract<TDraftOutcome, { ok: true }>): TDraftState => ({
  k: 'ready',
  draft: outcome.draft,
  text: outcome.draft.mode === SHEET_MODE.history ? '' : outcome.draft.text,
});

const loadingLabel = (mode: TDraftMode): string => {
  if (mode === SHEET_MODE.history) return t('next.handoff.loadingHistory');
  if (mode === SHEET_MODE.excerpt) return t('next.handoff.loading');
  return t('next.handoff.writing');
};

const SheetBody = ({
  lead,
  modes,
  here = null,
  onDraft,
  onSend,
  onClose,
  sendLabel,
}: Omit<IHandoffSheetProps, 'open' | 'title'>) => {
  const [place, setPlace] = useState<TPlace>(here ? PLACE.here : PLACE.new);
  // The kind chosen for each place; until then the first one offered there, which can change while the sheet is open.
  const [picked, setPicked] = useState<Partial<Record<TPlace, TSheetMode>>>({});
  const inPlace = place === PLACE.here ? here : null;
  const offered: readonly TSheetMode[] = inPlace ? inPlace.modes : modes;
  const choice = picked[place];
  const mode = choice && offered.includes(choice) ? choice : (offered[0] ?? SHEET_MODE.excerpt);
  const drafted: TDraftMode | null = inPlace || mode === SHEET_MODE.link ? null : mode;
  const [drafts, setDrafts] = useState<Partial<Record<TDraftMode, TDraftState>>>({});
  const [sending, setSending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const asked = useRef(new Set<TDraftMode>());

  const ask = (which: TDraftMode) => {
    asked.current.add(which);
    setDrafts((now) => ({ ...now, [which]: { k: 'loading' } }));
    void onDraft(which).then((outcome) =>
      setDrafts((now) => ({
        ...now,
        [which]: outcome.ok ? readyState(outcome) : { k: 'failed', reason: outcome.reason },
      })),
    );
  };

  // Each kind is asked the first time it is shown; a note takes the agent a while, an excerpt is at once.
  useEffect(() => {
    if (drafted && !asked.current.has(drafted)) ask(drafted);
  });

  const state: TDraftState | null = drafted && (drafts[drafted] ?? { k: 'loading' });
  const text = state?.k === 'ready' ? state.text.trim() : '';
  const tooLong = [...text].length > HANDOFF_TEXT_MAX;
  const historyReady = state?.k === 'ready' && state.draft.mode === SHEET_MODE.history;
  const canSend = !state || (state.k === 'ready' && (historyReady || (text !== '' && !tooLong)));

  const send = async () => {
    if (!canSend) return;
    setError(null);
    setSending(true);
    try {
      if (inPlace) await inPlace.onSend(mode === SHEET_MODE.link ? mode : SHEET_MODE.history);
      else {
        const draft = state?.k === 'ready' ? state.draft : null;
        await onSend(mode, text, draft?.mode === SHEET_MODE.history ? draft.artifact.id : undefined);
      }
      onClose();
    } catch (failure) {
      setError(failure instanceof Error && failure.message ? failure.message : t('next.handoff.failed'));
    } finally {
      setSending(false);
    }
  };

  return (
    <form
      onSubmit={(event) => {
        event.preventDefault();
        void send();
      }}
    >
      <div className="hx-modal__body hx-hsheet">
        {here && (
          <>
            <Segmented
              label={t('next.handoff.placeLabel')}
              value={place}
              options={[
                { value: PLACE.here, label: t('next.handoff.place.here') },
                { value: PLACE.new, label: t('next.handoff.place.new') },
              ]}
              onChange={(next) => {
                setError(null);
                setPlace(next);
              }}
              disabled={sending}
            />
            <p className="hx-hsheet__hint">{inPlace ? inPlace.lead : lead}</p>
          </>
        )}
        {offered.length > 1 && (
          <Segmented
            label={t('next.handoff.modeLabel')}
            value={mode}
            options={offered.map((m) => ({ value: m, label: t(MODE_LABEL[m]) }))}
            onChange={(next) => {
              setError(null);
              setPicked((now) => ({ ...now, [place]: next }));
            }}
            disabled={sending}
          />
        )}
        <p className="hx-hsheet__hint">{t(MODE_HINT[mode])}</p>
        {drafted && state?.k === 'loading' && (
          <div className="hx-hsheet__wait" role="status">
            <Skeleton className="hx-hsheet__sk" />
            <span>{loadingLabel(drafted)}</span>
          </div>
        )}
        {drafted && state?.k === 'failed' && (
          <div className="hx-hsheet__fail" role="alert">
            <span>{state.reason}</span>
            <button type="button" className="hx-btn" data-variant="ghost" onClick={() => ask(drafted)}>
              {t('next.load.retry')}
            </button>
          </div>
        )}
        {drafted && state?.k === 'ready' && (
          <>
            {state.draft.mode === SHEET_MODE.history ? (
              <div className="hx-hsheet__history">
                <strong>{sizeOf(state)}</strong>
                <span>{t('next.handoff.historyReady')}</span>
              </div>
            ) : (
              <>
                <textarea
                  className="hx-hsheet__text"
                  aria-label={t('next.handoff.textLabel')}
                  value={state.text}
                  disabled={sending}
                  onChange={(event) => {
                    const value = event.target.value;
                    setDrafts((now) => ({ ...now, [drafted]: { ...state, text: value } }));
                  }}
                  onKeyDown={(event) => {
                    if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) {
                      event.preventDefault();
                      event.currentTarget.form?.requestSubmit();
                    }
                  }}
                />
                <p className="hx-hsheet__size" data-over={tooLong || undefined}>
                  {tooLong ? t('next.handoff.tooLong') : sizeOf(state)}
                </p>
              </>
            )}
          </>
        )}
        {error && (
          <p className="hx-create__err" role="alert">
            {error}
          </p>
        )}
      </div>
      <div className="hx-modal__foot">
        <span className="hx-spacer" />
        <button type="button" className="hx-btn" data-variant="ghost" onClick={onClose}>
          {t('next.rowMenu.cancel')}
        </button>
        <button
          type="submit"
          className="hx-btn hx-create__ok"
          data-variant="primary"
          data-busy={sending}
          disabled={!canSend || sending}
        >
          <span>{sendLabel}</span>
          <span className="hx-gate__spin" aria-hidden="true" />
        </button>
      </div>
    </form>
  );
};

/** The sheet itself: a dialog on a wide window, a sheet from below on the phone (the Modal's own), both animated out. */
const HandoffSheet = ({ open, onClose, title, ...body }: IHandoffSheetProps) => (
  <Modal
    open={open}
    onClose={onClose}
    title={title}
    lead={body.here ? undefined : body.lead}
    boxClass="hx-create hx-hsheet-box"
  >
    <SheetBody {...body} onClose={onClose} />
  </Modal>
);

export default HandoffSheet;
