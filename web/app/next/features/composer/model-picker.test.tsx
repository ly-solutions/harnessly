// @vitest-environment jsdom
import { act, cleanup, fireEvent, render } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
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

  it('marks the pill apart from «model · depth», which reads as before', () => {
    const { pill } = open(choice({ ultracode: true }));
    expect(pill.dataset.ultracode).toBe('true');
    expect(pill.querySelector('.hx-model__ultra')?.getAttribute('aria-label')).toBe('Ultracode');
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
    const stops = slider.querySelectorAll<HTMLElement>('.hx-effort__stop');
    expect(stops).toHaveLength(levels.length);
    expect(stops[0].style.getPropertyValue('--k')).toBe('0');
    expect(stops[2].style.getPropertyValue('--k')).toBe('0.5');
    expect(stops[4].style.getPropertyValue('--k')).toBe('1');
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
    const segments = [...view.container.querySelectorAll<HTMLButtonElement>('.hx-seg__item')];
    expect(segments.map((s) => s.textContent)).toEqual(['Claude', 'OpenAI']);
    const handoff = view.container.querySelector<HTMLButtonElement>('.hx-option[data-handoff]');
    expect(handoff?.textContent).toContain('Continue in Codex');
    act(() => handoff?.click());
    expect(onPick).toHaveBeenCalledWith(codex, gpt);
    expect(onChange).not.toHaveBeenCalled();
  });

  it('shows only the chat’s own agent without one', () => {
    const view = render(<ModelPicker value={choice()} agents={[agent]} locked onChange={vi.fn()} />);
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-picker__center')?.click());
    expect(view.container.querySelector('.hx-seg')).toBeNull();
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

  it('is a tab of its own with the plan models, a line on what it is, and a pick hands the model over', () => {
    const onPick = vi.fn();
    const view = show({
      label: 'ChatGPT',
      sub: 'просто чат',
      models: [{ id: 'gpt-6.1-sol', label: 'GPT-6.1 Sol' }],
      signIn: null,
      onPick,
    });
    // ChatGPT is OpenAI's «Чат»: the only way of OpenAI here, so its tab opens it with no row of ways.
    const tab = [...view.container.querySelectorAll<HTMLButtonElement>('.hx-seg__item')].at(-1);
    expect(tab?.textContent).toBe('OpenAI');
    act(() => tab?.click());
    expect(tab?.getAttribute('aria-pressed')).toBe('true');
    expect(view.container.querySelector('.hx-picker__modes')).toBeNull();
    expect(view.container.querySelector('.hx-picker__about')).toBeNull();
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

  it('shows the window that is nearest to its end, the week one only when it presses too', () => {
    const view = render(
      <ModelPicker value={choice()} agents={[agent]} locked onChange={vi.fn()} limits={limits} />,
    );
    const pill = view.container.querySelector<HTMLButtonElement>('.hx-model');
    act(() => pill?.click());
    const wins = view.container.querySelectorAll('.hx-picker__limits .hx-limb__win');
    expect(wins).toHaveLength(1);
    expect(view.container.querySelector('.hx-picker__limits')?.textContent).toMatch(/5 h.*18%/);
  });

  it('has no limits card without limits', () => {
    const view = render(<ModelPicker value={choice()} agents={[agent]} locked onChange={vi.fn()} />);
    act(() => view.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
    expect(view.container.querySelector('.hx-picker__limits')).toBeNull();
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
    expect(view.getByText(/Machine default: Auto/)).toBeTruthy();
    expect(view.queryByText(/This session:/)).toBeNull();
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
    expect(fresh.getByText(/Machine default: Auto/)).toBeTruthy();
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
    expect(view.getByText(/This session: Ask/)).toBeTruthy();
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
    expect(view.getByText(/This session: Ask/)).toBeTruthy();
    expect(view.getByText(/Changes once the agent confirms/)).toBeTruthy();
    expect(view.getByRole('radio', { name: 'Auto' }).getAttribute('aria-checked')).toBe('true');
  });
  it('offers Antigravity bypass only beside its bridge', () => {
    const agy = (canSwitch: boolean): IPickerAgent => ({
      ...agent,
      provider: 'antigravity',
      name: 'Antigravity',
      short: 'Antigravity',
      canSwitch,
    });
    const auto = (canSwitch: boolean) => {
      cleanup();
      const view = render(
        <ModelPicker
          value={choice({ provider: 'antigravity', permission: 'ask' })}
          agents={[agy(canSwitch)]}
          locked={false}
          onChange={vi.fn()}
        />,
      );
      act(() => view.container.querySelector<HTMLButtonElement>('.hx-model')?.click());
      return view.getByRole('radio', { name: 'Auto' }) as HTMLButtonElement;
    };
    expect(auto(false).disabled).toBe(true);
    expect(auto(true).disabled).toBe(false);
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
});
