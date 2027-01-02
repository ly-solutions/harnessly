// Direct fast computer-control client: talks straight to the runtime's warm live session
// (/api/v2/conversations/tab-desktop-control/computer/live) without creating a chat or waking a chat agent.
import { machineApi } from '@/next/core/net/machine';
import type { MachineId } from '@/next/protocol/v2';

export const DIRECT_CONTROL_CONV = 'tab-desktop-control';

export interface IDirectLiveEntry {
  at: number;
  kind: string;
  text?: string;
  status?: string;
}

export interface IDirectLiveTask {
  id: string;
  device: string;
  goal: string;
  app?: string;
  state: 'running' | 'needs_input' | 'completed' | 'stopped';
  reason?: string;
  summary?: string;
  question?: string;
  steps?: number;
  started?: number;
  ended?: number;
  entries?: IDirectLiveEntry[];
}

export interface IDirectStatus {
  running: boolean;
  state: IDirectLiveTask['state'];
  text: string;
  taskId: string;
}

const WARM_TTL_MS = 60_000;
const warmedAt = new Map<MachineId, number>();

let activePoll: { machine: MachineId; taskId: string; controller: AbortController } | null = null;

function routeOf(machine: MachineId, taskId?: string) {
  const suffix = taskId ? `/${encodeURIComponent(taskId)}` : '';
  return machineApi(machine).http(`/conversations/${DIRECT_CONTROL_CONV}/computer/live${suffix}`);
}

/** Format the most informative short Russian status line from a live task for the Control panel (text only, no TTS). */
export function summarizeDirectTask(task: IDirectLiveTask): string {
  if (task.state === 'needs_input' && task.question?.trim()) {
    return task.question.trim();
  }
  if (task.state === 'completed') {
    const summary = task.summary?.trim();
    const dur =
      task.started && task.ended && task.ended >= task.started
        ? ` · ${((task.ended - task.started) / 1000).toFixed(1)} с`
        : '';
    return (summary || 'Готово') + dur;
  }
  if (task.state === 'stopped') {
    if (task.reason === 'cancelled') return 'Остановлено';
    return task.summary?.trim() || 'Не удалось выполнить задачу';
  }
  const entries = task.entries ?? [];
  for (let i = entries.length - 1; i >= 0; i--) {
    const e = entries[i];
    if (!e) continue;
    if (e.kind === 'approval' && e.text) return `Подтвердите: ${e.text}`;
    if (e.kind === 'note' && e.text) return e.text;
    if (e.kind === 'batch' && e.text) return task.app ? `${task.app} · ${e.text}` : e.text;
    if (e.kind === 'look' && e.text) return task.app ? `${task.app} · Смотрю экран…` : 'Смотрю экран…';
  }
  return task.app ? `${task.app} · Выполняю…` : 'Выполняю…';
}

/** Warm the machine's direct live session ahead of time (as soon as the Control panel opens or mic starts). */
export function warmDirectComputer(machine: MachineId | null, now = Date.now()): void {
  if (!machine) return;
  const prev = warmedAt.get(machine);
  if (prev !== undefined && now - prev < WARM_TTL_MS) return;
  warmedAt.set(machine, now);
  void fetch(routeOf(machine), {
    method: 'POST',
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ action: 'warm' }),
  }).catch(() => undefined);
}

export function abortDirectPoll(): void {
  if (!activePoll) return;
  activePoll.controller.abort();
  activePoll = null;
}

/** Stop any running direct computer-control task on the machine immediately. */
export async function stopDirectComputer(machine: MachineId | null): Promise<void> {
  abortDirectPoll();
  if (!machine) return;
  try {
    await fetch(routeOf(machine), {
      method: 'POST',
      credentials: 'include',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ action: 'stop' }),
    });
  } catch {
    // Best-effort stop; Desktop also cancels local Cua batches directly.
  }
}

export type DirectRunResult =
  | { ok: true; task: IDirectLiveTask; steered: boolean }
  | { ok: false; unsupported: boolean; message: string };

/**
 * Submit a multi-step command straight to the warm live session (or steer an already running task on the fly),
 * then long-poll for live text status updates until completion.
 */
export async function runDirectComputer(
  machine: MachineId,
  opts: {
    text: string;
    device?: string;
    app?: string;
    onStatus: (status: IDirectStatus) => void;
  },
): Promise<DirectRunResult> {
  const previousTaskId = activePoll?.machine === machine ? activePoll.taskId : null;
  let res: Response;
  try {
    res = await fetch(routeOf(machine), {
      method: 'POST',
      credentials: 'include',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        action: 'submit',
        text: opts.text,
        ...(opts.device ? { device: opts.device } : {}),
        ...(opts.app ? { app: opts.app } : {}),
        steerIfBusy: true,
      }),
    });
  } catch {
    return { ok: false, unsupported: false, message: 'Нет связи с машиной. Проверьте подключение.' };
  }

  if (res.status === 404 || res.status === 405) {
    return { ok: false, unsupported: true, message: 'Прямой режим не поддерживается этим рантаймом.' };
  }

  let data: { task?: IDirectLiveTask; error?: string; code?: string } = {};
  try {
    data = (await res.json()) as typeof data;
  } catch {
    // Handled below via status check.
  }

  if (!res.ok || !data.task?.id) {
    if (data.code === 'bad_request' && /action: warm, steer or stop/i.test(data.error ?? '')) {
      return { ok: false, unsupported: true, message: data.error ?? '' };
    }
    return {
      ok: false,
      unsupported: false,
      message: data.error?.trim() || 'Не удалось запустить управление компьютером.',
    };
  }

  const task = data.task;
  const steered = previousTaskId === task.id;
  opts.onStatus({
    running: task.state === 'running' || task.state === 'needs_input',
    state: task.state,
    text: steered ? `Уточнил: ${opts.text.slice(0, 120)}` : summarizeDirectTask(task),
    taskId: task.id,
  });

  if (task.state === 'running' || task.state === 'needs_input') {
    startPoll(machine, task, opts.onStatus);
  }
  return { ok: true, task, steered };
}

function startPoll(machine: MachineId, initial: IDirectLiveTask, onStatus: (status: IDirectStatus) => void) {
  abortDirectPoll();
  const controller = new AbortController();
  const entry = { machine, taskId: initial.id, controller };
  activePoll = entry;

  void (async () => {
    let seen = initial.entries?.length ?? 0;
    let lastState = initial.state;
    let lastText = '';
    while (!controller.signal.aborted && activePoll === entry) {
      let res: Response;
      try {
        const url = `${routeOf(machine, initial.id)}?waitMs=15000&after=${seen}`;
        res = await fetch(url, {
          method: 'GET',
          credentials: 'include',
          signal: controller.signal,
        });
      } catch {
        break;
      }
      if (controller.signal.aborted || activePoll !== entry) break;
      if (!res.ok) break;
      let body: { task?: IDirectLiveTask } = {};
      try {
        body = (await res.json()) as { task?: IDirectLiveTask };
      } catch {
        break;
      }
      const next = body.task;
      if (!next) break;
      seen = next.entries?.length ?? seen;
      const running = next.state === 'running' || next.state === 'needs_input';
      const text = summarizeDirectTask(next);
      if (text !== lastText || next.state !== lastState) {
        lastText = text;
        lastState = next.state;
        onStatus({ running, state: next.state, text, taskId: next.id });
      }
      if (!running) break;
    }
    if (activePoll === entry) activePoll = null;
  })();
}

/** Test helper: reset warm cache and active poll. */
export function resetDirectComputerForTest(): void {
  abortDirectPoll();
  warmedAt.clear();
}
