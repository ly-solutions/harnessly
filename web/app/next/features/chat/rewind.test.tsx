// @vitest-environment jsdom
import { useState } from 'react';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { pinLocale } from '@/next/i18n';
import {
  FilesNotComparable,
  RewindActions,
  RewindablePrompt,
  RewoundRow,
  type IRewindActions,
  type RewindSending,
} from '@/next/features/chat/rewind';
import type { RewoundItem } from '@/next/features/chat/types';
import type { RewindPlan } from '@/next/protocol/v2';

beforeAll(() => {
  pinLocale('ru');
  // The phone's layout: the question is a bottom sheet, opened by the tap itself.
  window.matchMedia = ((query: string) => ({
    matches: true,
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  })) as unknown as typeof window.matchMedia;
});
afterEach(cleanup);

const PLAN: RewindPlan = {
  entryId: 't2',
  turns: 2,
  files: { at: 1, changes: [{ path: 'src/pay.ts', change: 'changed' }], more: 0 },
};

const actionsOf = (over: Partial<IRewindActions> = {}): IRewindActions => ({
  can: (turnId) => turnId !== 't1',
  busy: false,
  turns: () => 2,
  plan: () => Promise.resolve(PLAN),
  draft: () => null,
  keep: vi.fn(),
  sending: () => null,
  seen: vi.fn(),
  watch: () => () => undefined,
  rewind: vi.fn(() => Promise.resolve()),
  stop: vi.fn(() => Promise.resolve()),
  undo: vi.fn(() => Promise.resolve()),
  rewound: () => Promise.resolve({ turns: [], entries: [], beforeTurnId: null }),
  ...over,
});

const prompt = (actions: IRewindActions | null, turnId = 't2') =>
  render(
    <RewindActions value={actions}>
      <RewindablePrompt turnId={turnId} text="Покажи адаптер">
        <p>bubble</p>
      </RewindablePrompt>
    </RewindActions>,
  );

/** The message in a chat that knows how its edit goes, as the page does (bindings/rewind-edits.ts). */
const Chat = ({ actions, shown }: { actions: IRewindActions; shown: boolean }) => {
  const [sending, setSending] = useState<RewindSending | null>(null);
  const live: IRewindActions = {
    ...actions,
    sending: () => sending,
    seen: () => setSending(null),
    rewind: async (turnId, text, files) => {
      setSending({ k: 'busy', files, since: Date.now() });
      try {
        await actions.rewind(turnId, text, files);
        setSending(null);
      } catch (error) {
        setSending({ k: 'failed', reason: (error as Error).message });
        throw error;
      }
    },
  };
  return (
    <RewindActions value={live}>
      {shown && (
        <RewindablePrompt turnId="t2" text="Покажи адаптер">
          <p>bubble</p>
        </RewindablePrompt>
      )}
    </RewindActions>
  );
};

describe('going on from an earlier message', () => {
  it('offers nothing without the chat’s rewinds, nor on the first message', () => {
    prompt(null);
    expect(screen.queryByText('Изменить и продолжить отсюда')).toBeNull();
    cleanup();
    prompt(actionsOf(), 't1');
    expect(screen.queryByText('Изменить и продолжить отсюда')).toBeNull();
  });

  it('edits the message in place and sends it with the conversation only', async () => {
    const actions = actionsOf();
    prompt(actions);
    fireEvent.click(screen.getByText('Изменить и продолжить отсюда'));
    const field = screen.getByLabelText('Новый текст сообщения');
    expect((field as HTMLTextAreaElement).value).toBe('Покажи адаптер');
    fireEvent.change(field, { target: { value: 'Покажи только маппинг' } });
    await act(async () => {});
    fireEvent.click(screen.getByText('Отправить'));
    await act(async () => {});
    expect(await screen.findByText('src/pay.ts')).toBeTruthy();
    fireEvent.click(screen.getByText('Только разговор'));
    await act(async () => {});
    expect(actions.rewind).toHaveBeenCalledWith('t2', 'Покажи только маппинг', false);
  });

  it('cannot take the files back without a snapshot', async () => {
    prompt(actionsOf({ plan: () => Promise.resolve({ ...PLAN, files: null }) }));
    fireEvent.click(screen.getByText('Изменить и продолжить отсюда'));
    await act(async () => {});
    fireEvent.click(screen.getByText('Отправить'));
    await act(async () => {});
    expect(await screen.findByText('Нет снимка файлов с того момента')).toBeTruthy();
    expect(screen.getByText('Разговор и файлы').closest('button')?.disabled).toBe(true);
  });

  it('asks to stop the agent first while it works', () => {
    const actions = actionsOf({ busy: true });
    prompt(actions);
    fireEvent.click(screen.getByText('Изменить и продолжить отсюда'));
    expect(screen.getByText('Отправить').closest('button')?.disabled).toBe(true);
    fireEvent.click(screen.getByText('Остановить'));
    expect(actions.stop).toHaveBeenCalled();
  });
});

describe('the turns a rewind left behind', () => {
  const item = (undoUntil: number | null): RewoundItem => ({
    kind: 'rewound',
    key: 'rewound:1',
    n: 0,
    at: 1,
    turns: 3,
    files: true,
    undoUntil,
  });

  it('reads «Откатено 3 хода» and can be taken back while its time lasts', () => {
    const actions = actionsOf();
    render(
      <RewindActions value={actions}>
        <RewoundRow item={item(Date.now() + 10_000)} />
      </RewindActions>,
    );
    expect(screen.getByText(/Откатено 3 хода/)).toBeTruthy();
    fireEvent.click(screen.getByText('Вернуть'));
    expect(actions.undo).toHaveBeenCalled();
  });

  it('says that it did not come back, also when its time has passed meanwhile', async () => {
    vi.useFakeTimers();
    try {
      const undo = () =>
        new Promise<void>((_, reject) => setTimeout(() => reject(new Error('папка занята')), 5000));
      render(
        <RewindActions value={actionsOf({ undo })}>
          <RewoundRow item={item(Date.now() + 300)} />
        </RewindActions>,
      );
      fireEvent.click(screen.getByText('Вернуть'));
      await act(() => vi.advanceTimersByTimeAsync(4000));
      expect(screen.getByText('Вернуть').closest('button')?.disabled).toBe(true);
      await act(() => vi.advanceTimersByTimeAsync(2000));
      expect(screen.getByRole('alert').textContent).toBe('Не вернулось: папка занята');
      expect(screen.queryByText('Не вернулось, ещё раз')).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it('has no «Вернуть» once it cannot be taken back', () => {
    render(
      <RewindActions value={actionsOf()}>
        <RewoundRow item={item(null)} />
      </RewindActions>,
    );
    expect(screen.queryByText('Вернуть')).toBeNull();
  });
});

describe('the conversation goes back without the count of the files', () => {
  const open = async (over: Partial<IRewindActions>) => {
    const actions = actionsOf(over);
    const view = prompt(actions);
    fireEvent.click(screen.getByText('Изменить и продолжить отсюда'));
    fireEvent.click(screen.getByText('Отправить'));
    await act(async () => {});
    return { actions, view };
  };
  const pick = async (name: string) => {
    fireEvent.click(screen.getByText(name));
    await act(async () => {});
  };
  const withFiles = () => screen.getByText('Разговор и файлы').closest('button');

  it('when the count did not answer in time: the files say so, and are counted again in place', async () => {
    const plan = vi.fn<IRewindActions['plan']>(() => Promise.reject(new Error('не успели')));
    const { actions } = await open({ plan });
    expect(screen.getByText('Откатится 2 хода')).toBeTruthy();
    expect(withFiles()?.disabled).toBe(true);
    expect(screen.getAllByRole('status').some((el) => el.textContent === 'не успели')).toBe(true);
    plan.mockImplementation(() => Promise.resolve(PLAN));
    await pick('Посчитать ещё раз');
    expect(plan).toHaveBeenCalledTimes(2);
    expect(screen.getByText('src/pay.ts')).toBeTruthy();
    expect(withFiles()?.disabled).toBe(false);
    expect(document.activeElement).toBe(withFiles());
    expect(screen.queryByText('Посчитать ещё раз')).toBeNull();
    await pick('Только разговор');
    expect(actions.rewind).toHaveBeenCalledWith('t2', 'Покажи адаптер', false);
  });

  it('while the files are being counted', async () => {
    const { actions } = await open({ plan: () => new Promise(() => {}) });
    expect(screen.getByText('Смотрим, что изменится').closest('[role="status"]')).toBeTruthy();
    expect(withFiles()?.disabled).toBe(true);
    await pick('Только разговор');
    expect(actions.rewind).toHaveBeenCalled();
  });

  it('when the folder cannot be compared, with no other try', async () => {
    await open({ plan: () => Promise.reject(new FilesNotComparable('слишком много')) });
    expect(screen.getByText('слишком много')).toBeTruthy();
    expect(screen.queryByText('Посчитать ещё раз')).toBeNull();
    expect(screen.getByText('Только разговор').closest('button')?.disabled).toBe(false);
  });

  it('counts once while the chat goes on around it, and ends the count when the editor closes', async () => {
    const signals: AbortSignal[] = [];
    const plan = (_: string, signal: AbortSignal) => {
      signals.push(signal);
      return new Promise<RewindPlan>(() => {});
    };
    const { view } = await open({ plan });
    view.rerender(
      <RewindActions value={actionsOf({ plan })}>
        <RewindablePrompt turnId="t2" text="Покажи адаптер">
          <p>bubble</p>
        </RewindablePrompt>
      </RewindActions>,
    );
    expect(signals).toHaveLength(1);
    expect(signals[0].aborted).toBe(false);
    view.unmount();
    expect(signals[0].aborted).toBe(true);
  });
});

describe('the list of files is what will change now', () => {
  const NEWER: RewindPlan = {
    ...PLAN,
    files: { at: 1, changes: [...PLAN.files!.changes, { path: 'other.go', change: 'removed' }], more: 0 },
  };
  const later = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
  const press = async (name: string) => {
    fireEvent.click(screen.getByText(name));
    await act(async () => {});
  };
  const withFiles = () => screen.getByText('Разговор и файлы').closest('button');
  const editing = async () => {
    const plan = vi.fn<IRewindActions['plan']>(() => Promise.resolve(PLAN));
    const actions = actionsOf({ plan });
    prompt(actions);
    await press('Изменить и продолжить отсюда');
    return { plan, actions };
  };
  beforeEach(() => void vi.useFakeTimers());
  afterEach(() => void vi.useRealTimers());

  it('counted again at the question when the words took long, not when they did not', async () => {
    const { plan } = await editing();
    await later(3000);
    await press('Отправить');
    expect(plan).toHaveBeenCalledTimes(1);
    await press('Отправить');
    await later(30 * 60_000);
    let end: (p: RewindPlan) => void = () => undefined;
    plan.mockImplementation(() => new Promise((resolve) => (end = resolve)));
    await press('Отправить');
    expect(plan).toHaveBeenCalledTimes(2);
    expect(screen.queryByText('src/pay.ts')).toBeNull();
    expect(withFiles()?.disabled).toBe(true);
    await act(async () => end(NEWER));
    expect(screen.getByText('other.go')).toBeTruthy();
    expect(withFiles()?.disabled).toBe(false);
  });

  it('checked as it is picked: the same list goes on by itself, another one is asked about', async () => {
    const { plan, actions } = await editing();
    await press('Отправить');
    await later(60_000);
    plan.mockImplementation(() => Promise.resolve(NEWER));
    await press('Разговор и файлы');
    expect(actions.rewind).not.toHaveBeenCalled();
    expect(screen.getByText('other.go')).toBeTruthy();
    expect(screen.getByText(/файлы изменились/).closest('[role="status"]')).toBeTruthy();
    expect(document.activeElement).toBe(withFiles());
    await later(60_000);
    await press('Разговор и файлы');
    expect(actions.rewind).toHaveBeenCalledExactlyOnceWith('t2', 'Покажи адаптер', true);
  });

  it('a question closed during the check sends nothing', async () => {
    const { plan, actions } = await editing();
    await press('Отправить');
    await later(60_000);
    let end: (p: RewindPlan) => void = () => undefined;
    plan.mockImplementation(() => new Promise((resolve) => (end = resolve)));
    await press('Разговор и файлы');
    await press('Отправить');
    await act(async () => end(PLAN));
    expect(actions.rewind).not.toHaveBeenCalled();
  });
});

describe('an edit that takes its time', () => {
  const edit = () => fireEvent.click(screen.getByText('Изменить и продолжить отсюда'));
  const press = async (name: string) => {
    fireEvent.click(screen.getByText(name));
    await act(async () => {});
  };
  const field = () => screen.getByLabelText<HTMLTextAreaElement>('Новый текст сообщения');
  const inFlight = () => {
    let refuse: (why: Error) => void = () => undefined;
    const actions = actionsOf({
      draft: () => 'Другое',
      rewind: vi.fn(() => new Promise<void>((_, reject) => (refuse = reject))),
    });
    return { actions, refuse: (why: string) => act(async () => refuse(new Error(why))) };
  };
  beforeEach(() => void vi.useFakeTimers());
  afterEach(() => void vi.useRealTimers());

  it('stays busy past any answer’s term, says it may be closed, and keeps the words', async () => {
    const { actions } = inFlight();
    render(<Chat actions={actions} shown />);
    edit();
    fireEvent.change(field(), { target: { value: 'Третье' } });
    expect(actions.keep).toHaveBeenLastCalledWith('t2', 'Третье');
    await press('Отправить');
    await press('Только разговор');
    expect(screen.queryByText(/Машина ещё возвращает/)).toBeNull();
    await act(() => vi.advanceTimersByTimeAsync(60_000));
    expect(screen.getAllByText('Машина ещё возвращает. Можно закрыть: текст сохранится').length).toBe(1);
    await press('Только разговор');
    expect(actions.rewind).toHaveBeenCalledTimes(1);
    await press('Закрыть');
    expect(actions.keep).not.toHaveBeenCalledWith('t2', null);
  });

  it('is told under the message with its editor closed, and so is why it did not go', async () => {
    const { actions, refuse } = inFlight();
    render(<Chat actions={actions} shown />);
    edit();
    await press('Отправить');
    await press('Только разговор');
    await act(() => vi.advanceTimersByTimeAsync(5000));
    await press('Закрыть');
    await act(() => vi.advanceTimersByTimeAsync(500));
    expect(screen.getByText('Отправляем вашу правку').closest('[role="status"]')).toBeTruthy();
    await press('Открыть правку');
    expect(field().readOnly).toBe(true);
    expect(screen.getByText(/Машина ещё возвращает/)).toBeTruthy();
    await press('Закрыть');
    await act(() => vi.advanceTimersByTimeAsync(500));
    await refuse('папка не вернулась');
    expect(screen.getByRole('alert').textContent).toContain('папка не вернулась');
    await press('Открыть правку');
    expect(field().value).toBe('Другое');
    expect(field().readOnly).toBe(false);
    expect(screen.getByRole('alert').textContent).toBe('папка не вернулась');
    await press('Отмена');
    await act(() => vi.advanceTimersByTimeAsync(500));
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('is no longer watched when the chat is left, not only when its editor is closed', async () => {
    const unwatch = vi.fn();
    const watch = vi.fn(() => unwatch);
    const actions = { ...inFlight().actions, watch };
    const view = render(<Chat actions={actions} shown />);
    edit();
    await press('Отправить');
    await press('Только разговор');
    expect(watch).toHaveBeenCalledWith('t2');
    expect(unwatch).not.toHaveBeenCalled();
    view.rerender(<Chat actions={actions} shown={false} />);
    expect(unwatch).toHaveBeenCalledTimes(1);
  });

  it('shows the words left unsent, and the original on demand', () => {
    const actions = actionsOf({ draft: () => 'Недописанное' });
    prompt(actions);
    fireEvent.click(screen.getByText('Изменить и продолжить отсюда'));
    const field = screen.getByLabelText<HTMLTextAreaElement>('Новый текст сообщения');
    expect(field.value).toBe('Недописанное');
    fireEvent.click(screen.getByText('Исходный текст'));
    expect(field.value).toBe('Покажи адаптер');
    expect(actions.keep).toHaveBeenLastCalledWith('t2', null);
    expect(screen.queryByText('Исходный текст')).toBeNull();
  });

  it('asks with Ctrl+Enter', async () => {
    prompt(actionsOf({ plan: () => new Promise(() => {}) }));
    fireEvent.click(screen.getByText('Изменить и продолжить отсюда'));
    fireEvent.keyDown(screen.getByLabelText('Новый текст сообщения'), { key: 'Enter', ctrlKey: true });
    await act(async () => {});
    expect(screen.getByText('Только разговор')).toBeTruthy();
  });
});
