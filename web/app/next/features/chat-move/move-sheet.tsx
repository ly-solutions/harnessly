// «Перенести чат»: where the chat goes on, on which model, and what becomes of the project's files. Three short blocks;
// what needs no decision is said in a sentence, not asked. The main button says what the press will do, and is never
// dead while something can be done: an agent at work is waited for or stopped, a missing model opens the list of them.
// A machine that cannot take the chat stays in the list with the reason. Nothing here picks another model silently.
import { useCallback, useEffect, useRef, useState } from 'react';
import Modal from '@/next/features/shell/modal';
import MoveModels from '@/next/features/chat-move/move-models';
import {
  calledOf,
  chatAgentsOf,
  filesPlan,
  filesText,
  firstOption,
  moveGroups,
  optionOf,
  placeOf,
  reasonOf,
  sameOption,
  type ICurrentModel,
  type IMediaModel,
  type IMoveOption,
  type TMoveFiles,
} from '@/next/features/chat-move/plan';
import {
  MoveError,
  type IMoveAgent,
  type IMoveModel,
  type IMoveRequest,
  type IMoveTarget,
  type IMoveTargets,
} from '@/next/features/chat-move/api';
import type { IPickerAgent } from '@/next/features/composer/agents';
import { LEVEL, levelOf } from '@/next/features/limits/model';
import { uuidv7 } from '@/next/core/ids';
import Icon from '@/next/ui/icon';
import Segmented from '@/next/ui/segmented';
import Switch from '@/next/ui/switch';
import { t } from '@/next/i18n';
import '@/next/styles/picker.css';
import '@/next/styles/chat-move.css';

export interface IMoveChoice {
  target: IMoveTarget;
  /** The machine as the sentences call it: with its server where two have the same name. */
  called: string;
  agent: IMoveAgent;
  model: IMoveModel;
  withoutFiles: boolean;
  withChanges?: boolean;
  opId: string;
}

/** What the page knows of the picked machine beyond the hub's answer. */
export interface IMoveFacts {
  agents: readonly IPickerAgent[];
  media: readonly IMediaModel[] | null;
  /** What is left of the account a model runs on, whole per cent; null where the machine does not say. */
  left: (agent: IMoveAgent, model: string) => number | null;
}

export interface IMoveSheetProps {
  open: boolean;
  onClose: () => void;
  load: () => Promise<IMoveTargets>;
  /** Moves the chat; rejects with the reason and leaves the sheet open. */
  onMove: (choice: IMoveChoice) => Promise<void>;
  /** Moves it once the agent is done; absent where the page cannot wait. */
  onWait?: (choice: IMoveChoice) => void;
  /** Stops the agent's turn now. */
  onStop?: () => Promise<unknown>;
  onSleep?: (choice: IMoveChoice | null) => Promise<void>;
  /** What the chat runs on now; null while the page does not know. */
  current: ICurrentModel | null;
  /** The name of the machine the chat is on. */
  here?: string;
  hostOf?: (machineId: string) => string | null;
  /** The agent is at work, as the page sees it: a change asks the machines again. */
  working?: boolean;
  facts?: IMoveFacts;
  onTarget?: (machineId: string | null) => void;
}

type TLoad = { k: 'loading' } | { k: 'failed'; reason: string } | { k: 'ready'; data: IMoveTargets };

const said = (failure: unknown, otherwise: string): string =>
  failure instanceof Error && failure.message ? failure.message : t(otherwise);

const NO_FACTS: IMoveFacts = { agents: [], media: null, left: () => null };
const NO_HOST = () => null;

type TBodyProps = Omit<IMoveSheetProps, 'open'> & {
  /** The machine whose models are on screen, as the title calls it; null: the dialog itself. */
  models: string | null;
  setModels: (machine: string | null) => void;
};

const SheetBody = ({
  load,
  onMove,
  onWait,
  onStop,
  onSleep,
  onClose,
  current,
  here = '',
  hostOf = NO_HOST,
  working = false,
  facts = NO_FACTS,
  onTarget,
  models,
  setModels,
}: TBodyProps) => {
  const [state, setState] = useState<TLoad>({ k: 'loading' });
  const [picked, setPicked] = useState<string | null>(null);
  const [wanted, setWanted] = useState<IMoveOption | null>(null);
  const [files, setFiles] = useState<TMoveFiles>('all');
  const [sleepAt, setSleepAt] = useState<string | null>(null);
  const [savingSleep, setSavingSleep] = useState(false);
  const [sending, setSending] = useState(false);
  const [stopping, setStopping] = useState(false);
  const [error, setError] = useState<{ text: string; stayed: boolean } | null>(null);
  // One id for the whole life of the sheet: a second press is the same move, never a second session.
  const [opId] = useState(uuidv7);
  const asked = useRef(0);
  const modelRow = useRef<HTMLButtonElement>(null);

  /** Quiet: the dialog is on screen already, a failed look leaves it as it is. */
  const run = useCallback(
    (quiet = false) => {
      const mine = ++asked.current;
      return load()
        .then(
          (data) => {
            if (mine === asked.current) setState({ k: 'ready', data });
          },
          (failure: unknown) => {
            if (mine === asked.current && !quiet)
              setState({ k: 'failed', reason: said(failure, 'next.moveVm.failed') });
          },
        )
        .finally(() => {
          if (mine === asked.current) setStopping(false);
        });
    },
    [load],
  );
  useEffect(() => {
    void run();
  }, [run]);
  const seen = useRef(working);
  useEffect(() => {
    if (seen.current === working) return;
    seen.current = working;
    void run(true);
  }, [working, run]);

  const data = state.k === 'ready' ? state.data : null;
  const source = data?.source;
  const targets = data?.targets ?? [];
  const target = targets.find((x) => x.machineId === picked && x.ok) ?? targets.find((x) => x.ok) ?? null;
  const targetId = target?.machineId ?? null;
  useEffect(() => {
    onTarget?.(targetId);
  }, [onTarget, targetId]);

  const names = [here, ...targets.map((x) => x.name)];
  const called = target ? calledOf(target, hostOf(target.machineId), names) : '';
  const agents = target ? chatAgentsOf(target, facts.media) : [];
  const groups = moveGroups(agents, facts.agents);
  const own = optionOf(agents, current);
  // What the person picked goes along from machine to machine while each has it; else the chat's own model.
  const option =
    optionOf(
      agents,
      wanted && {
        provider: wanted.agent.provider,
        profile: wanted.agent.profile || null,
        id: wanted.model.id,
      },
    ) ?? (current ? own : firstOption(agents));
  const group = option && groups.find((g) => g.agent === option.agent);
  const left = option ? facts.left(option.agent, option.model.id) : null;

  const plan = source && target ? filesPlan(source, target, files) : null;
  const busy = source?.busy === true;
  const empty = source !== undefined && !source.ok && !busy;
  const choice: IMoveChoice | null =
    target && option && plan
      ? {
          target,
          called,
          agent: option.agent,
          model: option.model,
          withoutFiles: plan.withoutFiles,
          ...(plan.withChanges ? { withChanges: true } : {}),
          opId,
        }
      : null;

  const canSleep =
    source?.sleepMove === true &&
    target?.sleepTarget === true &&
    target.filesOk &&
    target.changesOk === true &&
    choice !== null;
  const sleeping = sleepAt ?? source?.sleepTarget ?? '';
  const sleepName = targets.find((x) => x.machineId === sleeping)?.name ?? called;
  const saveSleep = async (on: boolean) => {
    if (!onSleep || (on && (!canSleep || !choice))) return;
    setError(null);
    setSavingSleep(true);
    try {
      await onSleep(on && choice ? { ...choice, withoutFiles: false, withChanges: true } : null);
      setSleepAt(on && choice ? choice.target.machineId : '');
    } catch (failure) {
      setError({ text: said(failure, 'next.moveVm.sleepFailed'), stayed: false });
    } finally {
      setSavingSleep(false);
    }
  };

  const stop = async () => {
    if (!onStop) return;
    setError(null);
    setStopping(true);
    try {
      await onStop();
    } catch (failure) {
      setStopping(false);
      setError({ text: said(failure, 'next.moveVm.stopFailed'), stayed: false });
    }
  };

  const openModels = () => setModels(called);
  // Back from the list the focus returns to the row it was opened from.
  const listed = useRef(false);
  useEffect(() => {
    if (listed.current && models === null) modelRow.current?.focus();
    listed.current = models !== null;
  }, [models]);

  const waits = busy && onWait !== undefined;
  const canPress =
    target !== null && !empty && !sending && (option === null ? groups.length > 0 : !busy || waits);
  const press = async () => {
    if (!canPress) return;
    if (!choice) {
      openModels();
      return;
    }
    setError(null);
    if (waits) {
      onWait(choice);
      onClose();
      return;
    }
    setSending(true);
    try {
      await onMove(choice);
      onClose();
    } catch (failure) {
      const unsure = failure instanceof MoveError && failure.code === 'seal_unknown';
      setError({ text: said(failure, 'next.moveVm.failed'), stayed: !unsure });
      // What stopped it may be new (an edit in the folder, a machine that went away): the dialog looks again.
      void run(true);
    } finally {
      setSending(false);
    }
  };

  const pressText = (): string => {
    if (sending) return t('next.moveVm.sending');
    if (target && !option) return t('next.moveVm.model.pick');
    if (waits) return t('next.moveVm.sendAfter');
    if (error?.stayed) return t('next.moveVm.again');
    return plan?.withoutFiles ? t('next.moveVm.sendBare') : t('next.moveVm.send');
  };

  if (models !== null)
    return (
      <div className="hx-move__form">
        <MoveModels
          machine={called}
          groups={groups}
          picked={option}
          own={own}
          left={facts.left}
          onPick={(next) => {
            setWanted(next);
            setError(null);
            setModels(null);
          }}
        />
      </div>
    );

  const lowLeft = left !== null && levelOf(left) !== LEVEL.ok;
  return (
    <form
      className="hx-move__form"
      onSubmit={(event) => {
        event.preventDefault();
        void press();
      }}
    >
      <div className="hx-modal__body hx-move">
        {state.k === 'loading' && (
          <div className="hx-move__sec" role="status">
            <p className="hx-move__l">{t('next.moveVm.loading')}</p>
            <div className="hx-move__sk" />
            <div className="hx-move__sk" />
          </div>
        )}
        {state.k === 'failed' && (
          <div className="hx-move__note" data-tone="bad" role="alert">
            <Icon name="circle-alert" />
            <span>{state.reason}</span>
            <button
              type="button"
              className="hx-btn"
              data-size="sm"
              onClick={() => {
                setState({ k: 'loading' });
                void run();
              }}
            >
              {t('next.load.retry')}
            </button>
          </div>
        )}
        {data && targets.length === 0 && (
          <div className="hx-move__empty">
            <Icon name="server" />
            <span className="hx-move__n">{t('next.moveVm.none')}</span>
            <span className="hx-move__s">{t('next.moveVm.noneHint')}</span>
          </div>
        )}
        {empty && targets.length > 0 && (
          <p className="hx-move__note">
            <span>{t('next.moveVm.noHistory')}</span>
          </p>
        )}
        {source?.fromSnapshot && targets.length > 0 && (
          <p className="hx-move__note">
            <Icon name="history" />
            <span>{t('next.moveVm.fromSnapshot')}</span>
          </p>
        )}

        {targets.length > 0 && (
          <div className="hx-move__sec">
            <p className="hx-move__l">{t('next.moveVm.where')}</p>
            {targets.length === 1 ? (
              <div className="hx-move__row" data-static="true" data-off={!targets[0].ok || undefined}>
                <Icon name="server" />
                <span className="hx-move__t">
                  <span className="hx-move__n">{targets[0].name}</span>
                  <span className="hx-move__s">{placeOf(targets[0], hostOf(targets[0].machineId))}</span>
                </span>
                {!targets[0].ok && <span className="hx-move__side">{reasonOf(targets[0])}</span>}
              </div>
            ) : (
              <div className="hx-move__list" role="radiogroup" aria-label={t('next.moveVm.where')}>
                {targets.map((x) => {
                  const why = reasonOf(x);
                  const active = targetId === x.machineId;
                  return (
                    <button
                      key={x.machineId}
                      type="button"
                      role="radio"
                      aria-checked={active}
                      className="hx-move__row"
                      disabled={!x.ok || sending}
                      onClick={() => {
                        setError(null);
                        setFiles('all');
                        setPicked(x.machineId);
                      }}
                    >
                      <Icon name="server" />
                      <span className="hx-move__t">
                        <span className="hx-move__n">{x.name}</span>
                        <span className="hx-move__s">{placeOf(x, hostOf(x.machineId))}</span>
                      </span>
                      {why && (
                        <span className="hx-move__side" data-tone={x.ok ? 'warn' : undefined}>
                          {why}
                        </span>
                      )}
                      <span className="hx-move__ck">{active && <Icon name="check" />}</span>
                    </button>
                  );
                })}
              </div>
            )}
          </div>
        )}

        {target && !empty && (
          <div className="hx-move__sec">
            <p className="hx-move__l">{t('next.moveVm.agent')}</p>
            <button
              ref={modelRow}
              type="button"
              className="hx-move__row hx-move__pick"
              data-tone={option ? undefined : 'warn'}
              disabled={sending}
              onClick={openModels}
            >
              <i
                className="hx-agent"
                data-agent={group?.mark ?? current?.provider ?? 'claude'}
                aria-hidden="true"
              />
              <span className="hx-move__t">
                <span className="hx-move__n">
                  {option ? option.model.label : t('next.moveVm.model.pick')}
                </span>
                <span className="hx-move__s" data-tone={!option || lowLeft ? 'warn' : undefined}>
                  {option
                    ? [
                        group?.name,
                        sameOption(own, option) && current ? t('next.moveVm.model.same') : null,
                        left === null ? null : t('next.limits.left', { left }),
                      ]
                        .filter(Boolean)
                        .join(', ')
                    : current && groups.length > 0
                      ? t('next.moveVm.model.missing', { model: current.label, machine: called })
                      : t('next.moveVm.reason.agent')}
                </span>
              </span>
              <Icon name="chevron-right" size="sm" />
            </button>
          </div>
        )}

        {plan && !empty && (
          <div className="hx-move__sec">
            <p className="hx-move__l">{t('next.moveVm.files')}</p>
            {plan.choice && (
              <Segmented<TMoveFiles>
                label={t('next.moveVm.files')}
                value={files}
                options={[
                  {
                    value: 'all',
                    label: t(source?.fromSnapshot ? 'next.moveVm.files.repo' : 'next.moveVm.files.all'),
                  },
                  { value: 'none', label: t('next.moveVm.files.none') },
                ]}
                disabled={sending}
                onChange={(next) => {
                  setError(null);
                  setFiles(next);
                }}
              />
            )}
            <p className="hx-move__hint">{filesText(plan.why)}</p>
          </div>
        )}

        {busy && target && (
          <div className="hx-move__note" role="status">
            <Icon name="loader-circle" className="hx-move__spin" />
            <span>{t(waits ? 'next.moveVm.busy' : 'next.moveVm.sourceBusy')}</span>
            {onStop && (
              <button
                type="button"
                className="hx-btn"
                data-size="sm"
                disabled={stopping}
                onClick={() => void stop()}
              >
                {t(stopping ? 'next.moveVm.stopping' : 'next.moveVm.stop')}
              </button>
            )}
          </div>
        )}

        {source?.sleepMove && onSleep && (canSleep || sleeping !== '') && (
          <div className="hx-move__sleep">
            <span className="hx-move__t">
              <span className="hx-move__n">{t('next.moveVm.sleepTitle')}</span>
              <span className="hx-move__s">{t('next.moveVm.sleepHint', { machine: sleepName })}</span>
            </span>
            <Switch
              label={t('next.moveVm.sleepTitle')}
              checked={sleeping !== ''}
              disabled={sending || savingSleep}
              onChange={(on) => void saveSleep(on)}
            />
          </div>
        )}

        {error && (
          <div className="hx-move__note" data-tone="bad" role="alert">
            <Icon name="circle-alert" />
            <span>
              {error.text}
              {error.stayed && <span className="hx-move__stayed">{t('next.moveVm.stayed')}</span>}
            </span>
          </div>
        )}
      </div>
      <div className="hx-modal__foot">
        <button type="button" className="hx-btn" data-variant="ghost" onClick={onClose}>
          {t(target && !empty ? 'next.rowMenu.cancel' : 'next.modal.close')}
        </button>
        {state.k !== 'failed' && targets.length > 0 && !empty && (
          <button
            type="submit"
            className="hx-btn hx-create__ok"
            data-variant="primary"
            data-busy={sending}
            disabled={!canPress}
          >
            <span>{pressText()}</span>
            <span className="hx-gate__spin" aria-hidden="true" />
          </button>
        )}
      </div>
    </form>
  );
};

/** Forgets the models' step when the dialog goes away, after its closing has played. */
const Unmount = ({ run }: { run: () => void }) => {
  useEffect(() => run, [run]);
  return null;
};

/** The sheet: a dialog on a wide window, a sheet from below on the phone (the Modal's own), both animated out. */
const MoveSheet = ({ open, onClose, ...body }: IMoveSheetProps) => {
  const [models, setModels] = useState<string | null>(null);
  const forget = useCallback(() => setModels(null), []);
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={models === null ? t('next.moveVm.title') : t('next.moveVm.models.title', { machine: models })}
      lead={models === null ? t('next.moveVm.lead') : undefined}
      onBack={models === null ? undefined : forget}
      boxClass={models === null ? 'hx-create hx-move-box' : 'hx-create hx-move-box hx-move-box--models'}
    >
      <SheetBody {...body} onClose={onClose} models={models} setModels={setModels} />
      <Unmount run={forget} />
    </Modal>
  );
};

export type { IMoveRequest };
export default MoveSheet;
