// Going on from an earlier message: the person's own message offers «Изменить и продолжить отсюда» on hover
// (a long press on the phone) and becomes an editor in place. Sending it asks one thing, «Только разговор» or
// «Разговор и файлы» (the folder back to its snapshot after the turn before, with the files that would change), and
// the turns from that message on fold into one line, «Откатено N ходов», that opens to show them as they were.
// The conversation alone waits for nothing: only the files choice depends on the machine's count of them, and says
// inside itself that it is counting, or why it could not, with another try.
import {
  createContext,
  use,
  useEffect,
  useEffectEvent,
  useId,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from 'react';
import type { RewoundItem, SayEntry, UserEntry } from '@/next/features/chat/types';
import type { Entry, FileChange, RewindPlan, Turn, TurnsPage } from '@/next/protocol/v2';
import { Button } from '@/next/ui/button';
import Icon from '@/next/ui/icon';
import Popover from '@/next/ui/popover';
import { PRESENCE, usePresence, useSeen } from '@/next/ui/presence';
import usePending, { isBusy, PENDING } from '@/next/ui/use-pending';
import { plural, t } from '@/next/i18n';
import Md from '@/next/features/chat/md';
import '@/next/styles/chat.css';

/** An edit after it was sent, until it is done: on its way since then, or not gone and why. */
export type RewindSending = { k: 'busy'; files: boolean; since: number } | { k: 'failed'; reason: string };

/** What the feed's rewinds ask of the chat; each promise rejects with the words of why it did not happen. */
export interface IRewindActions {
  /** Whether the message that opened this turn can be edited and the chat go on from it. */
  can: (turnId: string) => boolean;
  /** The agent works or waits for an answer: it is stopped first. */
  busy: boolean;
  /** How many turns go away, as the feed has them; null when it cannot tell. */
  turns: (turnId: string) => number | null;
  /** What the files would do; aborting `signal` ends the machine's count. */
  plan: (turnId: string, signal: AbortSignal) => Promise<RewindPlan>;
  /** The words of an edit left unsent, and keeping them (null: there is nothing to keep). */
  draft: (turnId: string) => string | null;
  keep: (turnId: string, text: string | null) => void;
  /** The edit that is on its way or did not go, whether or not its editor stayed open; null when there is none. */
  sending: (turnId: string) => RewindSending | null;
  /** The person has seen why it did not go. */
  seen: (turnId: string) => void;
  /** An editor of the message is on screen until the answer is called. */
  watch: (turnId: string) => () => void;
  /** Settles only when it is known how it ended, or nobody could say; `sending` tells how it goes meanwhile. */
  rewind: (turnId: string, text: string, files: boolean) => Promise<void>;
  stop: () => Promise<void>;
  undo: () => Promise<void>;
  rewound: (n: number) => Promise<TurnsPage>;
}

/** The files cannot be compared, and another try would not change that. */
export class FilesNotComparable extends Error {}

export const RewindActions = createContext<IRewindActions | null>(null);

/** The editor's exit, and the bubble's return after it. */
const EDITOR_EXIT_MS = 180;
/** A rewind that takes longer than this says so, and that the editor may be closed. */
const SENDING_SLOW_MS = 4000;
/** A count of the files is good for this long, or for as long as it took: then what it says is checked again. */
const COUNT_FRESH_MS = 10_000;
/** A long press on the phone shows the action. */
const LONG_PRESS_MS = 480;

const CHANGE_KEYS: Record<FileChange, string> = {
  restored: 'next.rewind.change.restored',
  changed: 'next.rewind.change.changed',
  removed: 'next.rewind.change.removed',
} as const;

type TPlanState =
  | { k: 'loading' }
  /** `until`: when it is too old to act on; `moved`: it is not what the person agreed to a moment ago. */
  | { k: 'ready'; plan: RewindPlan; until: number; moved: boolean }
  | { k: 'failed'; reason: string; final: boolean };

const reasonOf = (error: unknown): string => (error instanceof Error ? error.message : String(error));

/** What the files choice says of itself under its name. */
const filesHint = (plan: TPlanState): string | null => {
  if (plan.k !== 'ready') return null;
  const { files } = plan.plan;
  if (files === null) return t('next.rewind.noSnapshot');
  if (files.changes.length === 0) return t('next.rewind.filesSame');
  return plural(files.changes.length + files.more, 'next.rewind.filesWill');
};

/** What a person agrees to with the files choice. */
const filesKey = ({ files }: RewindPlan): string => JSON.stringify(files && [files.changes, files.more]);

interface IChoiceProps {
  /** How many turns go away; null when neither the feed nor the machine has said. */
  turns: number | null;
  plan: TPlanState;
  sending: RewindSending | null;
  onPick: (files: boolean) => void;
  onRecount: () => void;
}

/** The one question of a rewind: the conversation alone, or the files with it. */
const Choice = ({ turns, plan, sending, onPick, onRecount }: IChoiceProps) => {
  const stateId = useId();
  const withFiles = useRef<HTMLButtonElement>(null);
  // The person counts again, or the count is checked as they pick it: the focus goes on to what the count opened.
  const recounting = useRef(false);
  useEffect(() => {
    if (plan.k === 'failed') recounting.current = false;
    if (plan.k !== 'ready' || !recounting.current) return;
    recounting.current = false;
    withFiles.current?.focus();
  }, [plan.k]);
  const [recounted, setRecounted] = useState(false);
  const busy = sending?.k === 'busy';
  const files = plan.k === 'ready' ? plan.plan.files : null;
  const hint = filesHint(plan);
  return (
    <>
      <div className="hx-rewind-choice__title">
        {turns === null ? t('next.rewind.choiceLabel') : plural(turns, 'next.rewind.willRewind')}
      </div>
      <button
        type="button"
        className="hx-rewind-choice__opt"
        disabled={busy}
        data-busy={(busy && !sending.files) || undefined}
        onClick={() => onPick(false)}
      >
        <Icon name="message-square" size="sm" className="hx-rewind-choice__ic" />
        <span className="hx-rewind-choice__text">
          <span className="hx-rewind-choice__name">{t('next.rewind.chatOnly')}</span>
          <span className="hx-rewind-choice__hint">{t('next.rewind.chatOnlyHint')}</span>
        </span>
        <span className="hx-spin" aria-hidden="true" />
      </button>
      <button
        ref={withFiles}
        type="button"
        className="hx-rewind-choice__opt"
        disabled={busy || files === null}
        aria-describedby={plan.k === 'ready' ? undefined : stateId}
        data-busy={(busy && sending.files) || undefined}
        onClick={() => {
          recounting.current = true;
          onPick(true);
        }}
      >
        <Icon name="history" size="sm" className="hx-rewind-choice__ic" />
        <span className="hx-rewind-choice__text">
          <span className="hx-rewind-choice__name">{t('next.rewind.withFiles')}</span>
          {hint && <span className="hx-rewind-choice__hint">{hint}</span>}
        </span>
        <span className="hx-spin" aria-hidden="true" />
      </button>
      <div className="hx-rewind-choice__count" data-k={plan.k === 'ready' && plan.moved ? 'moved' : plan.k}>
        <span id={stateId} className="hx-rewind-choice__why" role="status">
          {plan.k === 'loading' && (
            <span className="hx-rewind-choice__counting" data-busy="true">
              <span className="hx-spin" aria-hidden="true" />
              {t('next.rewind.planLoading')}
            </span>
          )}
          {plan.k === 'failed' && plan.reason}
          {plan.k === 'ready' && plan.moved && t('next.rewind.filesMoved')}
        </span>
        {((plan.k === 'failed' && !plan.final) || (plan.k === 'loading' && recounted)) && (
          <button
            type="button"
            className="hx-msg-user__act hx-rewind-choice__again"
            aria-disabled={plan.k === 'loading' || busy || undefined}
            onClick={() => {
              if (plan.k === 'loading' || busy) return;
              recounting.current = true;
              setRecounted(true);
              onRecount();
            }}
          >
            {t('next.rewind.recount')}
          </button>
        )}
      </div>
      {files !== null && files.changes.length > 0 && (
        <ul className="hx-rewind-choice__files">
          {files.changes.map((c) => (
            <li key={c.path} className="hx-rewind-choice__file" data-change={c.change}>
              <span className="hx-rewind-choice__path">{c.path}</span>
              <span className="hx-rewind-choice__change">{t(CHANGE_KEYS[c.change])}</span>
            </li>
          ))}
          {files.more > 0 && (
            <li className="hx-rewind-choice__more">{plural(files.more, 'next.rewind.filesMore')}</li>
          )}
        </ul>
      )}
      <SendState sending={sending} />
    </>
  );
};

/** How the sending goes, once there is something to say: it takes long, or it failed. */
const SendState = ({ sending }: { sending: RewindSending | null }) => {
  const soon = useBefore(sending?.k === 'busy' ? sending.since + SENDING_SLOW_MS : null);
  if (sending === null) return null;
  if (sending.k === 'failed')
    return (
      <div className="hx-rewind-choice__state" data-tone="fail" role="alert">
        <Icon name="circle-alert" size="sm" />
        {sending.reason}
      </div>
    );
  return (
    !soon && (
      <div className="hx-rewind-choice__state" role="status">
        <Icon name="info" size="sm" />
        {t('next.rewind.sending')}
      </div>
    )
  );
};

/** Under the message whose editor is closed: its edit is on its way, or did not go and why. */
const SentAside = ({ sending, onOpen }: { sending: RewindSending; onOpen: () => void }) => {
  const failed = sending.k === 'failed';
  return (
    <div
      className="hx-rewindable__sent"
      role={failed ? 'alert' : 'status'}
      data-tone={failed ? 'fail' : undefined}
      data-busy={!failed || undefined}
    >
      {failed ? <Icon name="circle-alert" size="sm" /> : <span className="hx-spin" aria-hidden="true" />}
      <span>
        {failed ? t('next.rewind.asideFailed', { reason: sending.reason }) : t('next.rewind.asideSending')}
      </span>
      <button type="button" className="hx-msg-user__act" onClick={onOpen}>
        {t('next.rewind.asideOpen')}
      </button>
    </div>
  );
};

interface IEditorProps {
  turnId: string;
  text: string;
  closing: boolean;
  actions: IRewindActions;
  onClose: () => void;
}

/** The message as an editor in its place; sending it asks the rewind's one question. */
const Editor = ({ turnId, text, closing, actions, onClose }: IEditorProps) => {
  const [draft, setDraft] = useState(() => actions.draft(turnId) ?? text);
  const [plan, setPlan] = useState<TPlanState>({ k: 'loading' });
  const [attempt, setAttempt] = useState(0);
  const [asking, setAsking] = useState(false);
  const sending = actions.sending(turnId);
  const stop = usePending<'stop'>();
  const field = useRef<HTMLTextAreaElement>(null);
  /** The files the person agreed to return, while a count checks that this is still what would change. */
  const agreed = useRef<string | null>(null);

  const watch = useEffectEvent(() => actions.watch(turnId));
  useEffect(() => watch(), [turnId]);

  const words = draft.trim();
  const send = (files: boolean) => {
    agreed.current = null;
    actions.rewind(turnId, words, files).then(onClose, () => undefined);
  };

  // The files are counted from the moment the editor opens, so the question has its answer by the time the words are
  // ready, and again when that is too old at the question or at the pick (another chat or the person's own editor
  // writes to the folder too); not while the agent works, for it would change them. What else the chat does meanwhile
  // does not begin the count again, and an editor that closes ends it on the machine too.
  const count = useEffectEvent((signal: AbortSignal) => actions.plan(turnId, signal));
  const counted = useEffectEvent((p: RewindPlan, took: number) => {
    const want = agreed.current;
    agreed.current = null;
    const same = want === null || want === filesKey(p);
    setPlan({ k: 'ready', plan: p, until: Date.now() + Math.max(COUNT_FRESH_MS, took), moved: !same });
    if (want !== null && same) send(true);
  });
  const { busy } = actions;
  useEffect(() => {
    if (busy) {
      agreed.current = null;
      return;
    }
    const ctl = new AbortController();
    const began = Date.now();
    count(ctl.signal).then(
      (p) => !ctl.signal.aborted && counted(p, Date.now() - began),
      (error: unknown) => {
        if (ctl.signal.aborted) return;
        agreed.current = null;
        setPlan({ k: 'failed', reason: reasonOf(error), final: error instanceof FilesNotComparable });
      },
    );
    return () => {
      ctl.abort();
      setPlan({ k: 'loading' });
    };
  }, [turnId, busy, attempt]);
  const recount = () => setAttempt((n) => n + 1);
  /** Whether the list on screen may have become another since: the folder is not this chat's alone. */
  const stale = () => plan.k === 'ready' && plan.plan.files !== null && Date.now() > plan.until;

  useEffect(() => {
    const el = field.current;
    if (!el) return;
    el.focus({ preventScroll: true });
    el.setSelectionRange(el.value.length, el.value.length);
  }, []);

  const isSending = sending?.k === 'busy';
  const write = (next: string) => {
    setDraft(next);
    actions.keep(turnId, next === text || !next.trim() ? null : next);
  };
  const close = () => {
    if (sending?.k === 'failed') actions.seen(turnId);
    onClose();
  };
  const ask = (open: boolean) => {
    const can = open && !!words && (!busy || isSending);
    if (can && !asking && !isSending && stale()) recount();
    if (!can) agreed.current = null;
    setAsking(can);
  };
  const pick = (files: boolean) => {
    if (isSending) return;
    if (files && plan.k === 'ready' && stale()) {
      agreed.current = filesKey(plan.plan);
      recount();
    } else send(files);
  };
  const onKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.key === 'Escape') {
      event.preventDefault();
      close();
    }
    if (event.key === 'Enter' && (event.metaKey || event.ctrlKey) && words && (!busy || isSending)) {
      event.preventDefault();
      ask(true);
    }
  };

  return (
    <div className="hx-msg" data-kind="user">
      <div className="hx-rewind-edit" data-state={closing ? PRESENCE.closing : PRESENCE.open}>
        <textarea
          ref={field}
          className="hx-rewind-edit__field"
          value={draft}
          aria-label={t('next.rewind.editLabel')}
          rows={2}
          readOnly={isSending}
          onChange={(event) => write(event.target.value)}
          onKeyDown={onKeyDown}
        />
        {busy && !isSending && (
          <div className="hx-rewind-edit__note" role="status">
            <Icon name="info" size="sm" />
            <span>{t('next.rewind.busy')}</span>
            <Button
              size="sm"
              variant="ghost"
              icon="circle-stop"
              busy={isBusy(stop.phase)}
              onClick={() => stop.run('stop', actions.stop)}
            >
              {stop.phase === PENDING.failed ? t('next.rewind.stopFailed') : t('next.rewind.stop')}
            </Button>
          </div>
        )}
        {!asking && <SendState sending={sending} />}
        <div className="hx-rewind-edit__bar">
          {draft !== text && !isSending && (
            <Button size="sm" variant="ghost" icon="undo-2" onClick={() => write(text)}>
              {t('next.rewind.original')}
            </Button>
          )}
          <Button size="sm" variant="ghost" onClick={close}>
            {isSending ? t('next.rewind.close') : t('next.rewind.cancel')}
          </Button>
          <Popover
            open={asking}
            onOpenChange={ask}
            label={t('next.rewind.choiceLabel')}
            className="hx-rewind-choice"
            side="bottom"
            align="end"
            trigger={
              <Button size="sm" variant="primary" icon="send" disabled={!words || (busy && !isSending)}>
                {t('next.rewind.send')}
              </Button>
            }
          >
            <Choice
              turns={plan.k === 'ready' ? plan.plan.turns : actions.turns(turnId)}
              plan={plan}
              sending={sending}
              onPick={pick}
              onRecount={recount}
            />
          </Popover>
        </div>
      </div>
    </div>
  );
};

interface IRewindablePromptProps {
  turnId: string;
  text: string;
  /** The message as it is shown when it is not being edited. */
  children: ReactNode;
}

/** The person's message with «Изменить и продолжить отсюда»; without the chat's rewinds it is the message alone. */
export const RewindablePrompt = ({ turnId, text, children }: IRewindablePromptProps) => {
  const actions = use(RewindActions);
  const [editing, setEditing] = useState(false);
  const [revealed, setRevealed] = useState(false);
  const editor = usePresence(editing ? turnId : null, EDITOR_EXIT_MS);
  const press = useRef<ReturnType<typeof setTimeout> | null>(null);
  const holder = useRef<HTMLDivElement>(null);

  // A shown action goes with the next touch anywhere else.
  useEffect(() => {
    if (!revealed) return;
    const away = (event: PointerEvent) => {
      if (!holder.current?.contains(event.target as Node)) setRevealed(false);
    };
    document.addEventListener('pointerdown', away);
    return () => document.removeEventListener('pointerdown', away);
  }, [revealed]);
  useEffect(
    () => () => {
      if (press.current) clearTimeout(press.current);
    },
    [],
  );

  // The holder and the row of its action stand whether or not the message can be rewound: a bubble that goes out (no
  // turn yet) and the turn's prompt it becomes are one element, and the row does not grow when the action comes, so
  // nothing under it jumps and a bubble flying in from the field lands where it stands.
  const can = actions !== null && actions.can(turnId);
  if (can && editor.value !== null)
    return (
      <Editor
        turnId={turnId}
        text={text}
        closing={editor.state === PRESENCE.closing}
        actions={actions}
        onClose={() => setEditing(false)}
      />
    );
  const edit = () => {
    setRevealed(false);
    setEditing(true);
  };
  const sending = can ? actions.sending(turnId) : null;
  const release = () => {
    if (press.current) clearTimeout(press.current);
    press.current = null;
  };
  return (
    <div
      ref={holder}
      className="hx-rewindable"
      data-revealed={revealed || undefined}
      onPointerDown={(event) => {
        if (!can || event.pointerType !== 'touch') return;
        release();
        press.current = setTimeout(() => setRevealed(true), LONG_PRESS_MS);
      }}
      onPointerUp={release}
      onPointerCancel={release}
      onPointerMove={release}
    >
      {children}
      {sending && <SentAside sending={sending} onOpen={edit} />}
      <div className="hx-rewindable__acts">
        {can && !sending && (
          <button type="button" className="hx-msg-user__act hx-rewindable__act" onClick={edit}>
            <Icon name="pencil" size="sm" />
            {t('next.rewind.edit')}
          </button>
        )}
      </div>
    </div>
  );
};

const faces = (page: TurnsPage): { turn: Turn; prompt: UserEntry | null; answer: SayEntry | null }[] => {
  const byId = new Map<string, Entry>(page.entries.map((e) => [e.id, e]));
  return page.turns.map((turn) => {
    const prompt = byId.get(turn.id);
    const answer = turn.answerEntryId ? byId.get(turn.answerEntryId) : undefined;
    return {
      turn,
      prompt: prompt?.t === 'user' ? prompt : null,
      answer: answer?.t === 'say' ? answer : null,
    };
  });
};

type TBranch = { k: 'loading' } | { k: 'ready'; page: TurnsPage } | { k: 'failed'; reason: string };

/** The turns a rewind left behind, as they were: the person's words and the agent's answers, nothing to press. */
const Branch = ({ n }: { n: number }) => {
  const actions = use(RewindActions);
  const [branch, setBranch] = useState<TBranch>({ k: 'loading' });
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    if (!actions) return;
    let gone = false;
    actions.rewound(n).then(
      (page) => !gone && setBranch({ k: 'ready', page }),
      (error: unknown) => !gone && setBranch({ k: 'failed', reason: reasonOf(error) }),
    );
    return () => {
      gone = true;
    };
  }, [actions, n, attempt]);
  if (branch.k === 'loading')
    return (
      <div className="hx-rewound__state" data-busy="true" role="status">
        <span className="hx-spin" aria-hidden="true" />
        {t('next.rewind.branchLoading')}
      </div>
    );
  if (branch.k === 'failed')
    return (
      <div className="hx-rewound__state" data-tone="fail" role="alert">
        <Icon name="circle-alert" size="sm" />
        {branch.reason}
        <button
          type="button"
          className="hx-msg-user__act"
          onClick={() => {
            setBranch({ k: 'loading' });
            setAttempt((a) => a + 1);
          }}
        >
          {t('next.pending.retry')}
        </button>
      </div>
    );
  return (
    <ol className="hx-rewound__turns">
      {faces(branch.page).map(({ turn, prompt, answer }) => (
        <li key={turn.id} className="hx-rewound__turn">
          {prompt && (
            <div className="hx-rewound__prompt">
              <div className="hx-bubble">{prompt.text}</div>
            </div>
          )}
          {answer && (
            <div className="hx-rewound__answer">
              <Md md={answer.md} />
            </div>
          )}
        </li>
      ))}
    </ol>
  );
};

/** Whether the page's clock is before `until`; turns false by itself when it passes. */
const useBefore = (until: number | null): boolean => {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (until === null) return;
    const left = until - Date.now();
    if (left <= 0) return;
    const timer = setTimeout(() => setNow(Date.now()), left + 20);
    return () => clearTimeout(timer);
  }, [until]);
  return until !== null && now < until;
};

/** «Откатено N ходов»: a line in the feed where the turns were; it opens to show them, the last can be taken back. */
export const RewoundRow = ({ item }: { item: RewoundItem }) => {
  const actions = use(RewindActions);
  const [open, setOpen] = useState(false);
  const seen = useSeen(open);
  // The machine may take its time to bring the folder back: the action itself knows how it ended.
  const undo = usePending<'undo'>(null);
  const [notUndone, setNotUndone] = useState('');
  const takeBack = () =>
    actions?.undo().catch((error: unknown) => {
      setNotUndone(reasonOf(error));
      throw error;
    }) ?? Promise.resolve();
  const undoable = useBefore(item.undoUntil) && !!actions;
  const shown = usePresence(undoable || isBusy(undo.phase) ? true : null, EDITOR_EXIT_MS);
  // Its time has passed while the machine was at it: there is nothing left to press, only to be told.
  const late = undo.phase === PENDING.failed && !undoable;
  return (
    <div className="hx-rewound" aria-expanded={open}>
      <div className="hx-rewound__line">
        <button
          type="button"
          className="hx-rewound__head"
          aria-expanded={open}
          onClick={() => setOpen((o) => !o)}
        >
          <Icon name="history" size="sm" />
          <span>
            {plural(item.turns, 'next.rewind.rewound')}
            {item.files && ` · ${t('next.rewind.rewoundFiles')}`}
          </span>
          <Icon name="chevron-right" size="sm" className="hx-rewound__chev" />
        </button>
        {shown.value && actions && !late && (
          <span className="hx-rewound__undo" data-state={shown.state}>
            <button
              type="button"
              className="hx-msg-user__act"
              data-busy={isBusy(undo.phase) || undefined}
              disabled={isBusy(undo.phase)}
              onClick={() => undo.run('undo', takeBack)}
            >
              <Icon name="undo-2" size="sm" />
              {undo.phase === PENDING.failed ? t('next.rewind.undoFailed') : t('next.rewind.undo')}
              <span className="hx-spin" aria-hidden="true" />
            </button>
          </span>
        )}
      </div>
      {late && (
        <div className="hx-rewound__state" data-tone="fail" data-at="line" role="alert">
          <Icon name="circle-alert" size="sm" />
          {t('next.rewind.undoLate', { reason: notUndone })}
        </div>
      )}
      <div className="hx-rewound__body">
        <div>{seen && <Branch n={item.n} />}</div>
      </div>
    </div>
  );
};
