// @vitest-environment jsdom
import { cleanup, fireEvent, render, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { patchRoutine, type IRoutine, type IRoutinesList } from './api';
import ModelPicker from './model-picker';
import { tr } from './presentation';

vi.mock('./api', () => ({ MODELS: ['', 'sonnet'], patchRoutine: vi.fn(async () => ({})) }));
vi.mock('@/next/ui/toast', () => ({ toast: vi.fn() }));

const routine: IRoutine = {
  id: 'r',
  name: 'Digest',
  enabled: true,
  model: '',
  createdAt: '2026-03-01T10:00:00Z',
  updatedAt: '2026-03-01T11:00:00Z',
  promptTemplate: 'Digest',
  routine: {
    delivery: {},
    modelChain: [
      { provider: 'codex', model: 'a' },
      { provider: 'claude', model: 'b' },
    ],
  },
  trigger: { schedule: { cron: '0 9 * * *' } },
  next: [],
  last: [],
  stats: { runs: 0, ok: 0, quiet: 0, failed: 0 },
};
const list: IRoutinesList = {
  routines: [routine],
  defaultModel: '',
  capabilities: { workflowVersion: 1, features: [], restrictions: [], models: routine.routine.modelChain! },
};
const setup = () => {
  const props = { machine: 'm', r: routine, list, disabled: false, back: vi.fn(), reload: vi.fn() };
  const view = render(<ModelPicker {...props} />);
  return {
    view,
    props,
    save: view.getByRole('button', { name: tr('save') }) as HTMLButtonElement,
    handles: view.container.querySelectorAll<HTMLButtonElement>('.handle'),
  };
};
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});
describe('model picker', () => {
  it('changes priority locally with arrows and saves only on confirmation', async () => {
    const { handles, save, props } = setup();
    expect(save.disabled).toBe(true);
    fireEvent.keyDown(handles[0], { key: 'ArrowDown' });
    expect(patchRoutine).not.toHaveBeenCalled();
    fireEvent.click(save);
    await waitFor(() => expect(props.back).toHaveBeenCalled());
    expect(patchRoutine).toHaveBeenCalledWith('m', 'r', {
      modelChain: list.capabilities!.models.slice().reverse(),
      expectedUpdatedAt: routine.updatedAt,
    });
  });
  it('does not silently rebase a draft onto a newer snapshot', () => {
    const { view, props, save, handles } = setup();
    fireEvent.keyDown(handles[1], { key: 'ArrowUp' });
    view.rerender(<ModelPicker {...props} r={{ ...routine, updatedAt: '2026-03-01T12:00:00Z' }} />);
    expect(save.disabled).toBe(true);
    expect(view.getByText(tr('conflict'))).toBeTruthy();
    fireEvent.click(view.getByRole('button', { name: tr('refresh') }));
    expect(view.queryByText(tr('conflict'))).toBeNull();
    expect(save.disabled).toBe(true);
  });
  it('uses the touch grip and measured row heights at a non-unit scale', () => {
    const { view, handles, save } = setup();
    const stack = view.container.querySelector<HTMLElement>('.modelstack')!;
    const rows = Array.from(stack.children) as HTMLElement[];
    Object.defineProperty(stack, 'offsetHeight', { value: 208 });
    stack.getBoundingClientRect = () => new DOMRect(0, 0, 200, 104);
    rows[0].getBoundingClientRect = () => new DOMRect(0, 0, 200, 38);
    rows[1].getBoundingClientRect = () => new DOMRect(0, 42, 200, 62);
    rows[0].setPointerCapture = vi.fn();
    rows[0].hasPointerCapture = () => false;
    const pointer = (target: Element, type: string, y: number) => {
      const event = new MouseEvent(type, { bubbles: true, button: 0, clientY: y });
      Object.defineProperties(event, {
        pointerType: { value: 'touch' },
        pointerId: { value: 1 },
        isPrimary: { value: true },
      });
      fireEvent(target, event);
    };
    pointer(rows[0], 'pointerdown', 10);
    expect(rows[0].setPointerCapture).not.toHaveBeenCalled();
    pointer(handles[0], 'pointerdown', 10);
    expect(rows[0].setPointerCapture).toHaveBeenCalledWith(1);
    pointer(rows[0], 'pointercancel', 70);
    expect(save.disabled).toBe(true);
    pointer(handles[0], 'pointerdown', 10);
    pointer(rows[0], 'pointerup', 70);
    expect(save.disabled).toBe(false);
    expect(stack.lastElementChild).toBe(rows[0]);
  });
});
