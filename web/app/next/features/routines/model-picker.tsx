import { useEffect, useRef, useState, type PointerEvent } from 'react';
import { Button, RoundButton } from '@/next/ui/button';
import { clampTo, shiftsOf, slotOf } from '@/next/ui/drag-slots';
import Icon from '@/next/ui/icon';
import Tooltip from '@/next/ui/tooltip';
import { toast } from '@/next/ui/toast';
import type { MachineId } from '@/next/protocol/v2';
import { MODELS, patchRoutine, type IModelChoice, type IRoutine, type IRoutinesList } from './api';
import {
  modelKey,
  modelName,
  modelPatch,
  modelsOf,
  moveChoice,
  providerName,
  scalarOnly,
  tr,
} from './presentation';

interface IProps {
  machine: MachineId;
  r: IRoutine;
  list: IRoutinesList;
  disabled: boolean;
  back: () => void;
  reload: () => void;
}

const Agent = ({ choice }: { choice: IModelChoice }) => (
  <>
    <i className="hx-agent" data-agent={choice.provider} aria-hidden="true" />
    <span className="txt">
      <span className="title">{modelName(choice)}</span>
      <span className="sub">{providerName[choice.provider]}</span>
    </span>
  </>
);

// The stack stays in DOM order until drop. Positions and pointer are in viewport
// pixels, transforms and scrollTop in CSS pixels. DOMRect includes client zoom.
const useModelDrag = (move: (from: number, to: number) => void) => {
  const stop = useRef<(() => void) | null>(null);
  useEffect(() => () => stop.current?.(), []);
  return (event: PointerEvent<HTMLDivElement>, from: number) => {
    if (!event.isPrimary || event.button !== 0 || stop.current) return;
    const target = event.target as Element;
    if (target.closest('.remove') || (event.pointerType === 'touch' && !target.closest('.handle'))) return;
    const mover = event.currentTarget;
    const stack = mover.parentElement!;
    const surface = stack.closest<HTMLElement>('.surface');
    const rows = Array.from(stack.children) as HTMLElement[];
    event.preventDefault();
    for (const row of rows) for (const animation of row.getAnimations?.() ?? []) animation.cancel();
    const pointer = event.pointerId;
    const start = event.clientY;
    let y = start;
    let frame = 0;
    let to = from;
    const box = stack.getBoundingClientRect();
    const scale = box.height / stack.offsetHeight || 1;
    const spans = rows.map((row) => {
      const rect = row.getBoundingClientRect();
      return { start: rect.top - box.top, end: rect.bottom - box.top };
    });
    const held = spans[from];
    const draw = () => {
      const top = stack.getBoundingClientRect().top;
      const delta = clampTo(y - start + box.top - top, -held.start, box.height - held.end);
      to = slotOf(spans, from, (held.start + held.end) / 2 + delta);
      const offsets = shiftsOf(spans, from, to);
      offsets[from] = delta;
      rows.forEach((row, i) => {
        row.style.transform = 'translateY(' + offsets[i] / scale + 'px)';
      });
    };
    const paint = () => {
      frame = 0;
      if (surface) {
        const bounds = surface.getBoundingClientRect();
        const speed = Math.max(
          -14,
          Math.min(14, (Math.max(0, y - bounds.bottom + 44) - Math.max(0, bounds.top + 44 - y)) / 3),
        );
        const prev = surface.scrollTop;
        if (speed) surface.scrollTop += speed;
        if (surface.scrollTop !== prev) frame = requestAnimationFrame(paint);
      }
      draw();
    };
    const slide = (e: globalThis.PointerEvent) => {
      if (e.pointerId !== pointer) return;
      y = e.clientY;
      if (!frame) frame = requestAnimationFrame(paint);
    };
    const finish = (commit: boolean) => {
      cancelAnimationFrame(frame);
      mover.removeEventListener('pointermove', slide);
      mover.removeEventListener('pointerup', drop);
      mover.removeEventListener('lostpointercapture', cancel);
      mover.removeEventListener('pointercancel', cancel);
      window.removeEventListener('keydown', key);
      window.removeEventListener('blur', cancel);
      window.removeEventListener('resize', cancel);
      if (mover.hasPointerCapture(pointer)) mover.releasePointerCapture(pointer);
      stop.current = null;
      const before = rows.map((row) => row.getBoundingClientRect().top);
      delete stack.dataset.moving;
      delete mover.dataset.held;
      rows.forEach((row) => {
        row.style.transform = '';
      });
      const offsets = shiftsOf(spans, from, commit ? to : from);
      const top = stack.getBoundingClientRect().top;
      if (!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) {
        rows.forEach((row, i) => {
          const dy = (before[i] - top - spans[i].start - offsets[i]) / scale;
          if (Math.abs(dy) > 0.5)
            row.animate?.([{ transform: 'translateY(' + dy + 'px)' }, { transform: 'translateY(0)' }], {
              duration: 190,
              easing: 'cubic-bezier(.2,.8,.2,1)',
            });
        });
      }
      if (commit && from !== to) move(from, to);
    };
    const drop = (e: globalThis.PointerEvent) => {
      if (e.pointerId === pointer) {
        y = e.clientY;
        draw();
        finish(true);
      }
    };
    const cancel = () => finish(false);
    const key = (e: KeyboardEvent) => {
      if (e.key === 'Escape') cancel();
    };
    stop.current = cancel;
    mover.setPointerCapture(pointer);
    stack.dataset.moving = 'yes';
    mover.dataset.held = 'yes';
    mover.addEventListener('pointermove', slide);
    mover.addEventListener('pointerup', drop);
    mover.addEventListener('lostpointercapture', cancel);
    mover.addEventListener('pointercancel', cancel);
    window.addEventListener('keydown', key);
    window.addEventListener('blur', cancel);
    window.addEventListener('resize', cancel);
  };
};

const ModelPicker = ({ machine, r, list, disabled, back, reload }: IProps) => {
  // Pin the original version for the entire edit, including background refreshes.
  const [base, setBase] = useState(r);
  const [selected, setSelected] = useState(() => modelsOf(r));
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const legacy = scalarOnly(base, !!list.capabilities);
  const limit = !legacy && selected.length >= 8;
  const workflow = base.routine.workflow;
  const scoped = !!(workflow?.listen || workflow?.grants?.length);
  const choices: IModelChoice[] = legacy
    ? MODELS.filter(Boolean).map((model) => ({ model, provider: 'claude' as const }))
    : (list.capabilities?.models ?? []).filter((c) => !scoped || c.provider === 'antigravity');
  const available = choices.filter((c) => !selected.some((m) => modelKey(m) === modelKey(c)));
  const changed = selected.map(modelKey).join() !== modelsOf(base).map(modelKey).join();
  const stale = base.updatedAt !== r.updatedAt;
  const unavailable = !!list.capabilities && !base.updatedAt;
  const move = (from: number, to: number) => {
    setSelected((prev) => moveChoice(prev, from, to));
  };
  const drag = useModelDrag(move);
  const save = async () => {
    if (disabled || saving || stale || unavailable || !changed) return;
    setSaving(true);
    setError('');
    try {
      await patchRoutine(machine, r.id, modelPatch(base, selected, !!list.capabilities));
      toast(tr('saved'));
      back();
    } catch (e) {
      setError(String((e as Error)?.message ?? e));
    } finally {
      setSaving(false);
      reload();
    }
  };
  const tip = tr('move');
  return (
    <>
      <p className="page-note">{tr(legacy ? 'legacyModel' : 'orderHint')}</p>
      <div className="modelstack" aria-label={tr('order')} role="group" inert={saving}>
        {selected.map((choice, i) => (
          <div
            className="modelrow row"
            key={modelKey(choice)}
            onPointerDown={selected.length > 1 ? (e) => drag(e, i) : undefined}
          >
            <Tooltip label={tip}>
              <button
                type="button"
                className="handle"
                disabled={selected.length === 1}
                aria-label={tr('moveChoice', { name: modelName(choice), n: i + 1 })}
                aria-keyshortcuts="ArrowUp ArrowDown"
                onKeyDown={(e) => {
                  if (e.key === 'ArrowUp' || e.key === 'ArrowDown') {
                    e.preventDefault();
                    if (e.currentTarget.closest('[data-moving]')) return;
                    const button = e.currentTarget;
                    const stack = button.closest<HTMLElement>('.modelstack')!;
                    const rows = Array.from(stack.children) as HTMLElement[];
                    const positions = rows.map((row) => row.getBoundingClientRect().top);
                    const scale = stack.getBoundingClientRect().height / stack.offsetHeight || 1;
                    move(i, i + (e.key === 'ArrowUp' ? -1 : 1));
                    if (!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches)
                      requestAnimationFrame(() => {
                        rows.forEach((row, index) => {
                          if (!row.isConnected) return;
                          const dy = (positions[index] - row.getBoundingClientRect().top) / scale;
                          if (Math.abs(dy) > 0.5)
                            row.animate?.(
                              [{ transform: 'translateY(' + dy + 'px)' }, { transform: 'translateY(0)' }],
                              { duration: 200, easing: 'ease-out' },
                            );
                        });
                      });
                    requestAnimationFrame(() => {
                      if (button.isConnected) {
                        button.focus({ preventScroll: true });
                        button.scrollIntoView?.({ block: 'nearest' });
                      }
                    });
                  }
                }}
              >
                <span className="grip" aria-hidden="true" />
              </button>
            </Tooltip>
            <Agent choice={choice} />
            <span className="tiny priority">{i ? tr('fallback', { n: i }) : tr('primary')}</span>
            <RoundButton
              className="remove"
              variant="ghost"
              icon="x"
              label={tr('remove', { name: modelName(choice) })}
              disabled={selected.length === 1}
              onClick={() => setSelected(selected.filter((_, index) => index !== i))}
            />
          </div>
        ))}
      </div>
      <p className="tiny" role="status">
        {selected.length === 0
          ? workflow
            ? tr('auto')
            : tr('autoHint', { model: list.defaultModel || tr('auto') })
          : legacy
            ? modelName(selected[0])
            : selected.length === 1
              ? tr('strict')
              : joinOrder(selected)}
      </p>
      <h2 className="sectionheading">{tr('available')}</h2>
      {selected.length > 0 && (
        <button type="button" className="option add-model" disabled={saving} onClick={() => setSelected([])}>
          <Icon name="workflow" />
          <span className="title txt">{tr('auto')}</span>
          <Icon name="rotate-cw" />
        </button>
      )}
      {limit && <p className="sub">{tr('maxModels')}</p>}
      {available.map((choice) => (
        <button
          type="button"
          className="option add-model"
          disabled={saving || limit}
          key={modelKey(choice)}
          onClick={() => setSelected(legacy ? [choice] : [...selected, choice])}
        >
          <Agent choice={choice} />
          <Icon name="plus" />
        </button>
      ))}
      {!choices.length && <p className="sub">{tr('noModels')}</p>}
      {unavailable && <p className="sub">{tr('noRevision')}</p>}
      {stale && (
        <div className="alert" data-tone="warn">
          <span>{tr('conflict')}</span>
          <Button
            onClick={() => {
              setBase(r);
              setSelected(modelsOf(r));
              setError('');
            }}
          >
            {tr('refresh')}
          </Button>
        </div>
      )}
      {error && (
        <div role="alert" className="alert" data-tone="fail">
          {error}
        </div>
      )}
      <div className="actions model-actions">
        <Button
          variant="primary"
          busy={saving}
          disabled={disabled || stale || unavailable || !changed}
          onClick={() => void save()}
        >
          {tr('save')}
        </Button>
        <Button variant="ghost" disabled={saving} onClick={back}>
          {tr('cancel')}
        </Button>
      </div>
    </>
  );
};
const joinOrder = (choices: IModelChoice[]) => choices.map(modelName).join(' → ') + '. ' + tr('nextRun');
export default ModelPicker;
