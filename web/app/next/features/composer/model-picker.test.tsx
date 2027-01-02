// @vitest-environment jsdom
import { act, cleanup, fireEvent, render } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flush } from '@/next/core/store';
import { initialPrefsPending } from '@/next/stores/me';
import { QUICK_MODELS_STORAGE_KEY } from '@/next/features/composer/quick-models';
import ModelPicker from '@/next/features/composer/model-picker';
import {
  catalogNote,
  withModel,
  type IModelChoice,
  type IPickerAgent,
} from '@/next/features/composer/agents';
import type { AgentModel, Effort } from '@/next/protocol/v2';

// The wide window: the picker is a popover over the field, not the phone's sheet.
beforeEach(() => {
  window.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  })) as unknown as typeof window.matchMedia;
});
afterEach(cleanup);

const levels: Effort[] = ['low', 'medium', 'high', 'xhigh', 'max'];
const opus: AgentModel = {
  id: 'opus',
  label: 'Opus 5.5',
  hint: '',
  efforts: levels,
  defaultEffort: 'medium',
  ultracode: true,
};
const sonnet: AgentModel = {
  id: 'sonnet',
  label: 'Sonnet 5.5',
  hint: '',
  efforts: levels,
  defaultEffort: 'medium',
  ultracode: true,
};
const haiku: AgentModel = { id: 'haiku', label: 'Haiku 4.5', hint: '', efforts: [], defaultEffort: null };

const agent: IPickerAgent = {
  provider: 'claude',
  name: 'Claude Code',
  short: 'Claude',
  models: [opus, sonnet, haiku],
  canSwitch: true,
  available: true,
  status: 'ready',
};

const choice = (over: Partial<IModelChoice> = {}): IModelChoice => ({
  provider: 'claude',
  model: 'opus',
  effort: 'medium',
  ultracode: false,
  ...over,
});

const open = (
  value: IModelChoice,
  onChange = vi.fn(),
  offersUltracode?: boolean,
  ultracodeAsked?: boolean | null,
  pickerAgent: IPickerAgent = agent,
) => {
  const view = render(
    <ModelPicker
      value={value}
      agents={[pickerAgent]}
      locked
      onChange={onChange}
      offersUltracode={offersUltracode}
      ultracodeAsked={ultracodeAsked}
    />,
  );
  const pill = view.container.querySelector<HTMLButtonElement>('.hx-model');
  if (!pill) throw new Error('no pill');
  act(() => pill.click());
  return { view, pill, onChange };
};

const openProviderModel = (model: AgentModel) =>
  open(choice({ model: model.id, effort: null }), vi.fn(), undefined, undefined, {
    ...agent,
    models: [model],
  });

describe('a provider model in an existing conversation', () => {
  it('shows only its supported choices and separates the provider default from the active level', () => {
    const { view, onChange } = openProviderModel({
      id: 'qwen4-max',
      label: 'Qwen',
      hint: '',
      efforts: ['low', 'high', 'xhigh'],
      defaultEffort: 'high',
    });
    expect(
      view.getByText('Provider default: High. The agent has not reported the current level.'),
    ).toBeTruthy();
    expect(view.getByRole('slider').getAttribute('aria-valuenow')).toBeNull();
    expect(Array.from(view.container.querySelectorAll('.hx-effort__label'), (el) => el.textContent)).toEqual([
      'Low',
      'High',
      'Very high',
    ]);
    fireEvent.keyDown(view.getByRole('slider'), { key: 'ArrowRight' });
    expect(onChange).toHaveBeenCalled();
  });

  it('distinguishes an unreported capability from a model with no selectable level', () => {
    const { view } = openProviderModel({ ...haiku, id: 'custom', effortUnknown: true });
    expect(
      view.getByText('The provider has not reported which reasoning levels this model supports'),
    ).toBeTruthy();
    cleanup();
    expect(
      open(choice({ model: 'haiku', effort: null })).view.getByText('This model has one thinking level'),
    ).toBeTruthy();
  });
});

describe('ultracode in the picker', () => {
  it('is a chip of its own under the slider on a model that runs it, and turns on keeping the depth', () => {
    const { view, onChange } = open(choice());
    const toggle = view.getByRole('switch', { name: 'Ultracode' });
    expect(toggle.getAttribute('aria-checked')).toBe('false');
    expect(toggle.classList.contains('hx-picker__chip')).toBe(true);
    expect(toggle.dataset.on).toBeUndefined();
    act(() => toggle.click());
    expect(onChange).toHaveBeenCalledWith(choice({ ultracode: true }));
  });

  it('is not offered on a model without it, nor where the start does not take the mode', () => {
    expect(open(choice({ model: 'haiku', effort: null })).view.queryByRole('switch')).toBeNull();
    cleanup();
    const { view, pill } = open(choice({ ultracode: true }), vi.fn(), false);
    expect(view.queryByRole('switch')).toBeNull();
    expect(pill.dataset.ultracode).toBeUndefined();
  });

  it("keeps «model · depth» on the pill; Ultracode is the composer's own chip, not a mark on the pill", () => {
    const { pill } = open(choice({ ultracode: true }));
    expect(pill.dataset.ultracode).toBe('true');
    expect(pill.querySelector('.hx-model__ultra')).toBeNull();
    expect(pill.querySelector('.hx-model__name')?.textContent).toBe('Opus 5.5');
    expect(pill.querySelector('.hx-model__effort')?.textContent).toBe('Medium');
    cleanup();
    expect(open(choice()).pill.dataset.ultracode).toBeUndefined();
  });

  it('names every stop under the slider and marks the chosen one', () => {
    const { view } = open(choice());
    const labels = Array.from(view.container.querySelectorAll<HTMLElement>('.hx-effort__label'));
    expect(labels.map((label) => label.textContent)).toEqual([
      'Low',
      'Medium',
      'High',
      'Very high',
      'Maximum',
    ]);
    expect(labels.map((label) => label.dataset.chosen)).toEqual([
      undefined,
      'true',
      undefined,
      undefined,
      undefined,
    ]);
  });

  it('leaves the depth a slider of the model’s stops, whatever the mode', () => {
    const { view, onChange } = open(choice({ ultracode: true }));
    const slider = view.getByRole('slider');
    const stops = slider.querySelectorAll<HTMLElement>('.hx-esl__cell');
    expect(stops).toHaveLength(levels.length);
    expect(stops[0].dataset.k).toBe('0');
    expect(stops[2].dataset.k).toBe('2');
    expect(stops[4].dataset.k).toBe('4');
    expect(slider.style.getPropertyValue('--p')).toBe('0.25');
    fireEvent.keyDown(window, { key: 'ArrowRight' });
    expect(onChange).toHaveBeenCalledWith(choice({ effort: 'high', ultracode: true }));
  });

  it('shows on the pill the mode the agent was seen in, and an ask that waits only on the switch, said as waiting', () => {
    // Seen off, asked on: the pill stays plain, the switch is on and says it waits for the agent.
    const { view, pill } = open(choice(), vi.fn(), true, true);
    expect(pill.dataset.ultracode).toBeUndefined();
    expect(pill.querySelector('.hx-model__ultra')).toBeNull();
    const chip = view.getByRole('switch', { name: 'Ultracode' });
    expect(chip.dataset.on).toBeUndefined();
    expect(chip.dataset.pending).toBe('true');
    expect(chip.getAttribute('aria-checked')).toBe('true');
    cleanup();
    // Seen on, asked off: the pill still glows until the agent says it is off.
    const off = open(choice({ ultracode: true }), vi.fn(), true, false);
    expect(off.pill.dataset.ultracode).toBe('true');
    const offChip = off.view.getByRole('switch', { name: 'Ultracode' });
    expect(offChip.getAttribute('aria-checked')).toBe('false');
    expect(offChip.dataset.on).toBe('true');
    expect(offChip.dataset.pending).toBe('true');
  });

  it('says nothing waits once the agent is seen in the mode asked', () => {
    const { view, pill } = open(choice({ ultracode: true }), vi.fn(), true, true);
    expect(pill.dataset.ultracode).toBe('true');
    const chip = view.getByRole('switch', { name: 'Ultracode' });
    expect(chip.dataset.pending).toBeUndefined();
    expect(chip.dataset.on).toBe('true');
  });

  it('keeps the mode on to a model that runs it and drops it on one that does not', () => {
    const on = choice({ ultracode: true });
    expect(withModel(on, agent, sonnet).ultracode).toBe(true);
    expect(withModel(on, agent, haiku)).toEqual({
      provider: 'claude',
      model: 'haiku',
      effort: null,
      ultracode: false,
    });
  });
});

describe('several models for one prompt', () => {
  const openMulti = (chosen: IModelChoice[]) => {
    const onChange = vi.fn();
    const onToggle = vi.fn();
    const view = render(
      <ModelPicker
        value={chosen[0]}
        agents={[agent]}
        locked={false}
        onChange={onChange}
        multi={{ chosen, onToggle }}
      />,
    );
    const pill = view.container.querySelector<HTMLButtonElement>('.hx-model');
    if (!pill) throw new Error('no pill');
    act(() => pill.click());
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-picker__center')?.click());
    return { view, pill, onChange, onToggle };
  };

  it('shows how many more the prompt starts on, and marks the chosen models', () => {
    const { view, pill } = openMulti([choice(), choice({ model: 'sonnet' })]);
    expect(pill.querySelector('.hx-model__more')?.textContent).toBe('+1');
    const boxes = view.getAllByRole('checkbox');
    expect(boxes.map((box) => box.getAttribute('aria-checked'))).toEqual(['true', 'true', 'false']);
  });

  it('adds a model with the box or with Shift, and a plain click is the one model', () => {
    const { view, onChange, onToggle } = openMulti([choice()]);
    fireEvent.click(view.getByRole('checkbox', { name: 'Also run on Sonnet 5.5' }));
    expect(onToggle).toHaveBeenLastCalledWith(withModel(choice(), agent, sonnet));
    fireEvent.click(view.getByRole('option', { name: /Haiku 4.5/ }), { shiftKey: true });
    expect(onToggle).toHaveBeenLastCalledWith(withModel(choice(), agent, haiku));
    expect(onChange).not.toHaveBeenCalled();
    fireEvent.click(view.getByRole('option', { name: /Sonnet 5.5/ }));
    expect(onChange).toHaveBeenCalledWith(withModel(choice(), agent, sonnet));
  });
});

describe('a handoff from the picker', () => {
  const gpt: AgentModel = {
    id: 'gpt-5.5',
    label: 'GPT-5.5',
    hint: '',
    efforts: levels,
    defaultEffort: 'high',
  };
  const codex: IPickerAgent = { ...agent, provider: 'codex', name: 'Codex', short: 'Codex', models: [gpt] };

  it('waits for live preferences and the saved model instead of flashing stale or default choices', () => {
    localStorage.setItem(QUICK_MODELS_STORAGE_KEY, JSON.stringify(['claude:opus']));
    initialPrefsPending.set(true);
    const props = { value: choice(), locked: false, onChange: vi.fn() };
    const view = render(<ModelPicker {...props} agents={[agent]} />);
    const rows = () => view.container.querySelector('[role=listbox]')?.textContent;
    try {
      act(() => view.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
      act(() => view.container.querySelector<HTMLButtonElement>('.hx-picker__center')?.click());
      expect(rows()).toBe('');
      act(() => {
        localStorage.setItem(QUICK_MODELS_STORAGE_KEY, JSON.stringify(['codex:' + gpt.id]));
        window.dispatchEvent(new StorageEvent('storage', { key: QUICK_MODELS_STORAGE_KEY }));
        initialPrefsPending.set(false);
        flush();
      });
      expect(rows()).toBe('');
      view.rerender(<ModelPicker {...props} agents={[agent, codex]} />);
      expect(rows()).toContain(gpt.label);
      expect(rows()).not.toContain('Opus');
    } finally {
      initialPrefsPending.set(false);
      localStorage.removeItem(QUICK_MODELS_STORAGE_KEY);
    }
  });

  it('offers the other agent’s models as a handoff, and the chat’s own as the switch they were', () => {
    const onChange = vi.fn();
    const onPick = vi.fn();
    const view = render(
      <ModelPicker
        value={choice()}
        agents={[agent]}
        locked
        onChange={onChange}
        handoff={{ agents: [codex], onPick }}
      />,
    );
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-picker__center')?.click());
    // Quick access shows both Claude and Codex models; another agent's model is marked for handoff.
    const handoff = view.container.querySelector<HTMLButtonElement>('.hx-option[data-handoff]');
    expect(handoff?.textContent).toContain('GPT-5.5');
    act(() => handoff?.click());
    expect(onPick).toHaveBeenCalledWith(codex, gpt);
    expect(onChange).not.toHaveBeenCalled();
  });

  it('shows only the chat’s own agent without one', () => {
    const view = render(<ModelPicker value={choice()} agents={[agent]} locked onChange={vi.fn()} />);
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-picker__center')?.click());
    expect(view.queryByText('All models')).toBeNull();
    expect(view.container.querySelector('.hx-option[data-handoff]')).toBeNull();
  });
});

describe('ChatGPT beside the agents', () => {
  const show = (extra: Parameters<typeof ModelPicker>[0]['extra']) => {
    const view = render(
      <ModelPicker value={choice()} agents={[agent]} locked={false} onChange={vi.fn()} extra={extra} />,
    );
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-picker__vm')?.click());
    return view;
  };

  it('opens OpenAI Chat models from the row, and a pick hands the model over', () => {
    const onPick = vi.fn();
    const view = show({
      label: 'ChatGPT',
      sub: 'просто чат',
      models: [{ id: 'gpt-6.1-sol', label: 'GPT-6.1 Sol' }],
      signIn: null,
      onPick,
    });
    expect(view.getByText('OpenAI')).toBeTruthy();
    act(() => view.getByText('GPT-6.1 Sol').click());
    expect(onPick).toHaveBeenCalledWith('gpt-6.1-sol');
  });

  it('shows the sign-in in place of the models while nobody is signed in', () => {
    const view = show({
      label: 'ChatGPT',
      sub: 'просто чат',
      models: null,
      signIn: <button type="button">Войти</button>,
      onPick: vi.fn(),
    });
    expect(view.getByText('Войти')).toBeTruthy();
  });
});

describe('the limit on the pill (HRN-1496)', () => {
  const now = Math.floor(Date.now() / 1000);
  const limits = {
    state: 'ready',
    provider: 'claude',
    limits: {
      fiveHour: { usedPct: 82, resetsAt: now + 3600, forecast: null },
      sevenDay: { usedPct: 49, resetsAt: now + 3 * 86400, forecast: null },
      month: null,
      balance: null,
      estimate: false,
      unofficial: false,
      updatedAt: null,
      plan: null,
      error: null,
      rejected: false,
    },
    spend: null,
  } as const;

  it('shows the inline dual-ring limit chip with remaining percentage beside the model name', () => {
    const view = render(
      <ModelPicker value={choice()} agents={[agent]} locked onChange={vi.fn()} limits={limits} />,
    );
    const pill = view.container.querySelector<HTMLButtonElement>('.hx-model');
    act(() => pill?.click());
    const chip = view.container.querySelector('.hx-picker__center .hx-pk__lim');
    expect(chip).not.toBeNull();
    expect(chip?.textContent).toMatch(/18%/);
  });

  it('has no limits chip without limits', () => {
    const view = render(<ModelPicker value={choice()} agents={[agent]} locked onChange={vi.fn()} />);
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
    expect(view.container.querySelector('.hx-pk__lim')).toBeNull();
  });

  it('opens the Models list cleanly with per-provider allLimits even when updatedAt is in ms or double-scaled', () => {
    const codexAgent: IPickerAgent = {
      ...agent,
      provider: 'codex',
      name: 'Codex',
      short: 'Codex',
      models: [
        { id: 'gpt-6.2', label: 'GPT-6.2', hint: '', efforts: ['medium', 'high'], defaultEffort: 'high' },
      ],
    };
    const allLimits = {
      claude: { ...limits.limits, updatedAt: Date.now() },
      codex: {
        ...limits.limits,
        updatedAt: Date.now() * 1000,
        fiveHour: { usedPct: 30, resetsAt: now + 3600, forecast: null },
      },
      profiles: {},
      claudeSpend: null,
    };
    const view = render(
      <ModelPicker
        value={choice()}
        agents={[agent, codexAgent]}
        locked={false}
        onChange={vi.fn()}
        limits={{ ...limits, limits: { ...limits.limits, updatedAt: Date.now() * 1000 } }}
        allLimits={allLimits}
      />,
    );
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-picker__center')?.click());
    const rings = view.container.querySelectorAll('[data-pane="models"] .hx-pk__lim');
    expect(rings.length).toBeGreaterThanOrEqual(2);
  });
});

describe('scope of the permission mode and the catalog of the models (GitHub #124)', () => {
  const codex: IPickerAgent = {
    ...agent,
    provider: 'codex',
    name: 'Codex',
    short: 'Codex',
    defaultPermission: 'bypass',
    catalog: { source: 'static', fetchedAt: null, warnings: ['no cache'] },
  };
  it('labels a running session apart from the machine default', () => {
    const view = render(
      <ModelPicker value={choice({ provider: 'codex' })} agents={[codex]} locked onChange={vi.fn()} />,
    );
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
    expect(view.getByLabelText(/Machine default: Auto/)).toBeTruthy();
    expect(view.queryByLabelText(/This session:/)).toBeNull();
    cleanup();
    const fresh = render(
      <ModelPicker
        value={choice({ provider: 'codex' })}
        agents={[codex]}
        locked={false}
        onChange={vi.fn()}
      />,
    );
    act(() => fresh.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
    expect(fresh.getByLabelText(/Machine default: Auto/)).toBeTruthy();
  });
  it('shows the mode the session was started in, not the default changed since', () => {
    const view = render(
      <ModelPicker
        value={choice({ provider: 'codex' })}
        agents={[codex]}
        locked
        runsIn="ask"
        onChange={vi.fn()}
      />,
    );
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
    expect(view.getByLabelText(/This session: Ask/)).toBeTruthy();
  });
  it('keeps the current mode in the session label while a different mode awaits confirmation', () => {
    const view = render(
      <ModelPicker
        value={choice({ permission: 'ask' })}
        agents={[agent]}
        locked
        permissionAsked="bypass"
        onChange={vi.fn()}
      />,
    );
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
    expect(view.getByLabelText(/This session: Ask/)).toBeTruthy();
    expect(view.getByText(/Changes once the agent confirms/)).toBeTruthy();
    expect(view.getByRole('radio', { name: 'Auto' }).getAttribute('aria-checked')).toBe('true');
  });
  it('carries the modes that wait into a further change of model or depth', () => {
    const onChange = vi.fn();
    const view = render(
      <ModelPicker
        value={choice({ permission: 'bypass' })}
        agents={[agent]}
        locked
        ultracodeAsked
        permissionAsked="plan"
        onChange={onChange}
      />,
    );
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
    act(() => void fireEvent.keyDown(window, { key: 'ArrowRight' }));
    expect(onChange).toHaveBeenLastCalledWith(
      choice({ effort: 'high', permission: 'plan', ultracode: true }),
    );
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-picker__center')?.click());
    act(() => void fireEvent.click(view.getByRole('option', { name: /Sonnet 5.5/ })));
    expect(onChange).toHaveBeenLastCalledWith(
      choice({ model: 'sonnet', permission: 'plan', ultracode: true }),
    );
  });
  it('offers Antigravity bypass and main/advanced execution modes', () => {
    const agy: IPickerAgent = {
      ...agent,
      provider: 'antigravity',
      name: 'Antigravity',
      short: 'Antigravity',
      canSwitch: false,
    };
    const onChange = vi.fn();
    const view = render(
      <ModelPicker
        value={choice({ provider: 'antigravity', permission: 'bypass' })}
        agents={[agy]}
        locked={false}
        onChange={onChange}
      />,
    );
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
    expect((view.getByRole('radio', { name: 'Auto' }) as HTMLButtonElement).disabled).toBe(false);
    act(() => view.getByRole('switch', { name: 'Boost' }).click());
    expect(onChange).toHaveBeenCalledWith(expect.objectContaining({ agyMode: 'boost' }));
    act(() => view.getByText('Advanced modes').click());
    act(() => view.getByRole('switch', { name: 'Swarm' }).click());
    expect(onChange).toHaveBeenCalledWith(expect.objectContaining({ agyMode: 'swarm' }));
  });
  it('says the list is the built-in fallback, or a cache with its date', () => {
    expect(catalogNote(codex)).toContain('Built-in model list');
    expect(
      catalogNote({
        ...codex,
        catalog: { source: 'models-cache', fetchedAt: '2026-11-01T10:00:00Z', warnings: [] },
      }),
    ).toContain('cache');
    expect(catalogNote(agent)).toBeNull();
  });

  it('opens the inline New chat pane on cross-provider pick and sends the chosen mode (including link)', async () => {
    const onQuickHandoff = vi.fn().mockResolvedValue(undefined);
    const view = render(
      <ModelPicker
        value={choice()}
        agents={[agent]}
        locked
        onChange={vi.fn()}
        handoff={{ agents: [codex], onPick: vi.fn(), onQuickHandoff }}
      />,
    );
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-picker__center')?.click());
    const codexOpt = view.container.querySelector<HTMLButtonElement>('[role="option"][data-handoff="true"]');
    expect(codexOpt).not.toBeNull();
    act(() => codexOpt?.click());
    // Inline switch pane is active with Summary / Full context / Link cards
    expect(view.getByText('New chat')).toBeTruthy();
    const linkCard = view.getByRole('radio', { name: /Link to the chat/ });
    act(() => linkCard.click());
    expect(linkCard.getAttribute('aria-checked')).toBe('true');
    const confirmBtn = view.getByRole('button', { name: /Open new chat/ });
    await act(async () => {
      confirmBtn.click();
      await Promise.resolve();
    });
    expect(onQuickHandoff).toHaveBeenCalledWith(codex, codex.models[0], 'link');
  });

  it('disables Summary card in inline New chat pane when source provider limit is exhausted', () => {
    const future = Math.floor(Date.now() / 1000) + 3600;
    const view = render(
      <ModelPicker
        value={choice()}
        agents={[agent]}
        locked
        onChange={vi.fn()}
        limits={{
          state: 'ready',
          provider: 'claude',
          limits: {
            fiveHour: null,
            sevenDay: { usedPct: 100, resetsAt: future, forecast: null },
            month: null,
            balance: null,
            estimate: false,
            unofficial: false,
            updatedAt: null,
            plan: null,
            error: null,
            rejected: false,
          },
          spend: null,
        }}
        handoff={{ agents: [codex], onPick: vi.fn(), onQuickHandoff: vi.fn().mockResolvedValue(undefined) }}
      />,
    );
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-picker__center')?.click());
    const codexOpt = view.container.querySelector<HTMLButtonElement>('[role="option"][data-handoff="true"]');
    expect(codexOpt).not.toBeNull();
    act(() => codexOpt?.click());
    const summaryCard = view.getByRole('radio', { name: /Summary/ }) as HTMLButtonElement;
    const fullCard = view.getByRole('radio', { name: /Full context/ }) as HTMLButtonElement;
    expect(summaryCard.disabled).toBe(true);
    // The new agent reads the chat itself; the whole history stays the person's to choose.
    expect(view.getByRole('radio', { name: /Link to the chat/ }).getAttribute('aria-checked')).toBe('true');
    expect(fullCard.disabled).toBe(false);
  });

  it('renders the grouped provider accounts screen and persists chosen account', () => {
    const onPick = vi.fn();
    const future = Math.floor(Date.now() / 1000) + 3600;
    const list = [
      {
        id: 'm1:personal',
        provider: 'claude',
        machineId: 'm1',
        machineName: 'box-alpha',
        online: true,
        name: 'Personal',
        plan: 'Max',
        leftPct: 16,
        resetsAt: future,
      },
      {
        id: 'm2:team',
        provider: 'claude',
        machineId: 'm2',
        machineName: 'box-beta',
        online: true,
        name: 'Team',
        plan: 'Team',
        leftPct: 72,
        resetsAt: future,
      },
    ];
    const view = render(
      <ModelPicker
        value={choice()}
        agents={[agent]}
        locked={false}
        onChange={vi.fn()}
        accounts={{
          list,
          selectedId: 'm1:personal',
          active: list[0],
          isAuto: false,
          onPick,
          labelByKey: { claude: 'Personal' },
        }}
      />,
    );
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
    const acctBtn = view.getByRole('button', { name: /Personal · Max/ });
    act(() => acctBtn.click());
    expect(view.getByText('Claude account')).toBeTruthy();
    expect(view.getByText('box-alpha')).toBeTruthy();
    expect(view.getByText('box-beta')).toBeTruthy();
    act(() => view.getByRole('option', { name: /Auto/ }).click());
    expect(onPick).toHaveBeenCalledWith('auto');
  });
});

it('switches ChatGPT login and CLI independently without losing the model', () => {
  const gpt = { ...opus, id: 'gpt-test', label: 'Test GPT' };
  const codex: IPickerAgent = { ...agent, provider: 'codex', name: 'Codex', short: 'Codex', models: [gpt] };
  const work: IPickerAgent = { ...codex, profile: 'cx-work', vendor: 'gpt', name: 'Work', short: 'Work' };
  const bridge: IPickerAgent = { ...work, profile: 'gpt-cx-work', provider: 'claude' };
  const main: IPickerAgent = { ...bridge, profile: 'gpt', name: 'GPT' };
  const onChange = vi.fn();
  const view = render(
    <ModelPicker
      value={choice({ provider: 'codex', model: gpt.id, profile: 'cx-work' })}
      agents={[codex, work, main, bridge]}
      locked={false}
      onChange={onChange}
    />,
  );
  act(() => view.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
  const logins = view.container.querySelectorAll<HTMLButtonElement>('.hx-pk__logins button');
  expect(logins).toHaveLength(2);
  expect(view.getAllByText('Claude Code')).toHaveLength(1);
  expect(view.getAllByText('Codex CLI')).toHaveLength(1);
  fireEvent.click(view.getByText('Claude Code'));
  expect(onChange).toHaveBeenLastCalledWith(
    expect.objectContaining({ provider: 'claude', profile: 'gpt-cx-work', model: gpt.id }),
  );
  fireEvent.click(Array.from(logins).find((b) => !b.textContent?.includes('Work'))!);
  expect(onChange.mock.lastCall?.[0].provider).toBe('codex');
  expect(onChange.mock.lastCall?.[0].profile).toBeFalsy();
});

it('offers long-running Codex modes only when listed and returns to the model default', () => {
  const model: AgentModel = {
    ...haiku,
    id: 'gpt-test',
    label: 'Test GPT',
    efforts: ['low', 'high', 'ultra', 'persistent'],
    defaultEffort: 'high',
  };
  const cli: IPickerAgent = { ...agent, provider: 'codex', name: 'Codex', short: 'Codex', models: [model] };
  const value = choice({ provider: 'codex', model: model.id, effort: 'low' });
  const { view, onChange } = open(value, vi.fn(), false, null, cli);
  const help = view.getByRole('button', { name: /^Standard —/ });
  expect(help.closest('.hx-pk__fld')?.querySelector('.hx-picker__hint')).toBeNull();
  fireEvent.click(help);
  expect(onChange).not.toHaveBeenCalled();
  fireEvent.click(view.getByRole('button', { name: 'Persistent' }));
  expect(onChange).toHaveBeenLastCalledWith({ ...value, effort: 'persistent' });
  view.rerender(
    <ModelPicker value={{ ...value, effort: 'persistent' }} agents={[cli]} locked onChange={onChange} />,
  );
  fireEvent.click(view.getByRole('button', { name: 'Standard' }));
  expect(onChange).toHaveBeenLastCalledWith({ ...value, effort: 'high' });
  view.rerender(
    <ModelPicker
      value={value}
      agents={[{ ...cli, models: [{ ...model, efforts: ['low', 'high'] }] }]}
      locked
      onChange={onChange}
    />,
  );
  expect(view.queryByRole('button', { name: 'Persistent' })).toBeNull();
});

it('shows unconnected popular providers under Connect in All models and hides connected ones', () => {
  const onConnectProvider = vi.fn();
  const openai: IPickerAgent = { ...agent, provider: 'codex', name: 'OpenAI', short: 'OpenAI' };
  const view = render(
    <ModelPicker
      value={choice()}
      agents={[agent, openai]}
      locked={false}
      onChange={vi.fn()}
      onConnectProvider={onConnectProvider}
    />,
  );
  fireEvent.click(view.getByRole('button', { name: /Opus/i }));
  fireEvent.click(view.getAllByRole('button', { name: /Opus/i })[1]!);
  fireEvent.click(view.getByRole('button', { name: /All models/i }));
  const connectRows = Array.from(view.container.querySelectorAll('.hx-pk__row--connect')).map((el) =>
    el.textContent?.trim(),
  );
  expect(connectRows).toEqual(['Antigravity', 'Kimi Code', 'Qwen', 'GLM', 'DeepSeek', 'Other provider…']);
  fireEvent.click(view.getByRole('button', { name: 'GLM' }));
  expect(onConnectProvider).toHaveBeenCalledWith('glm');
});
