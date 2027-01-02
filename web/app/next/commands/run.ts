// Every command goes the same way (spec §3): POST /api/v2/cmd/<op> with its opId and the device header. The op is
// pending in opsStore at once; past slowMs it is slow («дольше обычного»); the runtime's result or no answer within
// cmdTimeoutMs ends it. An accepted command is done only once its channel has shown the result's seq — the page
// waits for the socket, not for a timer — and a retry sends the same body with the same opId.

import { conversationsStore } from '@/next/stores/conversations';
import { pageClock } from '@/next/core/clock';
import { uuidv7 } from '@/next/core/ids';
import { postCommand } from '@/next/core/net/http';
import { machineApi } from '@/next/core/net/machine';
import { hub } from '@/next/core/realtime/hub';
import { onReadsForgotten, readGeneration } from '@/next/stores/kept-reads';
import { agyBridged, limitsOf } from '@/next/stores/machines';
import { opsStore, type OpFailure, type OpState } from '@/next/stores/ops';
import {
  RETRYABLE_REFUSE_CODES,
  type CmdOutcome,
  type CommandBodies,
  type ConvId,
  type MachineId,
  type Op,
} from '@/next/protocol/v2';

/** A command's body without its opId; a union body (answer, conversation.create) stays a union. */
export type Body<K extends Op> = CommandBodies[K] extends infer B
  ? B extends unknown
    ? Omit<B, 'opId'>
    : never
  : never;

export interface OpHandle {
  opId: string;
  /** Resolves with the final state: done or failed; never rejects. */
  done: Promise<Extract<OpState, { k: 'done' | 'failed' }>>;
}

interface Sent {
  machine: MachineId;
  op: Op;
  body: Record<string, unknown>;
  /** When the command last ended (page time); null while it is on its way. */
  endedAt: number | null;
}

const sent = new Map<string, Sent>();
const running = new Map<string, OpHandle>();

/** An ended command is kept this long, for a retry and for its button; then its body and its state are forgotten. */
export const OP_KEPT_MS = 10 * 60_000;
/** The ended commands are looked through no more often than this. */
const SWEEP_EVERY_MS = 60_000;
let sweptAt = Number.NEGATIVE_INFINITY;

// Retry bodies contain the person's prompt. They must not be addressable
// after sign-out, even during the normal ten-minute retry window.
onReadsForgotten(() => {
  sent.clear();
  running.clear();
  sweptAt = Number.NEGATIVE_INFINITY;
});

/** Forgets the commands that ended more than OP_KEPT_MS ago. */
function sweep(now: number): void {
  if (now - sweptAt < SWEEP_EVERY_MS) return;
  sweptAt = now;
  for (const [opId, s] of sent) if (s.endedAt !== null && now - s.endedAt > OP_KEPT_MS) forgetOp(opId);
}

const retryableFailure = (f: OpFailure): boolean => {
  if (f.r === 'refused') return (RETRYABLE_REFUSE_CODES as readonly string[]).includes(f.code);
  if (f.code === 'http') return f.status >= 500 || f.status === 429;
  return true;
};

/** The native Antigravity CLI must not receive Claude-only controls or silently lose the person's choices. */
export const unsupportedAntigravityCommand = (
  op: Op,
  body: Record<string, unknown>,
  bridged = false,
): boolean => {
  const refused = ['rewind', 'rewind.undo', 'conversation.fork', 'conversation.merge', 'conversation.apps'];
  // A chat beside its ACP bridge takes model changes, approvals, question answers, steering and pictures over it.
  if (!bridged) refused.push('model', 'decide', 'answer');
  if (refused.includes(op)) return true;
  if (!bridged && ((op === 'send' && body.mode === 'steer') || (op === 'promote' && body.to === 'steer')))
    return true;
  if (!bridged && Array.isArray(body.attachmentIds) && body.attachmentIds.length > 0) return true;
  if (body.profile) return true;
  const model = body.model as { fast?: boolean; ultracode?: boolean; profile?: string } | null | undefined;
  if (model?.fast || model?.ultracode || model?.profile) return true;
  const first = body.first as { attachmentIds?: unknown[] } | undefined;
  return !bridged && (first?.attachmentIds?.length ?? 0) > 0;
};

/** Sends op to machine; opId defaults to a new UUIDv7 (send passes its clientId). */
export function runCommand<K extends Op>(
  machine: MachineId,
  op: K,
  body: Body<K>,
  opId: string = uuidv7(),
): OpHandle {
  const full = { ...body, opId } as Record<string, unknown>;
  const id = full.conversationId ?? full.id;
  const conversationId = typeof id === 'string' && id.startsWith('tab-') ? (id as ConvId) : null;
  const provider =
    full.provider ?? (conversationId ? conversationsStore.get(conversationId)?.provider : null);
  if (provider === 'antigravity' && unsupportedAntigravityCommand(op, full, agyBridged(machine))) {
    const final = {
      k: 'failed',
      op,
      machine,
      at: pageClock().now(),
      retryable: false,
      failure: { r: 'refused', code: 'unsupported' },
    } as const;
    opsStore.set(opId, final);
    return { opId, done: Promise.resolve(final) };
  }
  sweep(pageClock().now());
  sent.set(opId, { machine, op, body: full, endedAt: null });
  return execute(opId);
}

/** The same command again, same opId and body: the runtime answers what it answered, or does it now. */
export function retryCommand(opId: string): OpHandle | null {
  const s = sent.get(opId);
  if (!s) return null;
  const cur = running.get(opId);
  if (cur && opsStore.get(opId)?.k === 'pending') return cur;
  return execute(opId);
}

function execute(opId: string): OpHandle {
  const s = sent.get(opId) as Sent;
  s.endedAt = null;
  const clock = pageClock();
  const limits = limitsOf(s.machine);
  const since = clock.now();
  const owner = readGeneration();
  const current = () => owner === readGeneration() && sent.get(opId) === s;
  const detached = () =>
    ({
      k: 'failed',
      op: s.op,
      machine: s.machine,
      at: clock.now(),
      retryable: false,
      failure: { r: 'failed', code: 'network', status: null },
    }) as const;
  opsStore.set(opId, { k: 'pending', op: s.op, machine: s.machine, since, slow: false, stage: 'request' });
  const slowTimer = clock.setTimeout(() => {
    if (!current()) return;
    opsStore.patch(opId, (st) => (st?.k === 'pending' && st.since === since ? { ...st, slow: true } : st));
  }, limits.slowMs);

  const done = (async () => {
    const outcome: CmdOutcome = await postCommand(
      machineApi(s.machine).http(`/cmd/${s.op}`),
      s.body,
      limits.cmdTimeoutMs,
    );
    if (!current()) return detached();
    if (outcome.r === 'accepted' || outcome.r === 'queued') {
      const client = hub.client(s.machine);
      if (client?.isSubscribed(outcome.ch)) {
        opsStore.patch(opId, (st) => (st?.k === 'pending' ? { ...st, stage: 'effect' } : st));
        // The effect shows on the socket; a socket that is down shows it after the resume. The wait has the
        // command's term too, so a button never spins longer than cmdTimeoutMs past the answer.
        const effect = await client.waitSeq(outcome.ch, outcome.seq, limits.cmdTimeoutMs);
        if (!current()) return detached();
        // A missing last upsert (e.g. a rename) makes no sequence gap until the next event. Repair
        // the list now, without replaying a command the runtime already accepted.
        if (effect === 'late' && outcome.ch === 'convs') client.resnapshot('convs');
      }
      const final = { k: 'done', op: s.op, machine: s.machine, result: outcome, at: clock.now() } as const;
      opsStore.set(opId, final);
      return final;
    }
    const failure = outcome as OpFailure;
    const final = {
      k: 'failed',
      op: s.op,
      machine: s.machine,
      failure,
      retryable: retryableFailure(failure),
      at: clock.now(),
    } as const;
    opsStore.set(opId, final);
    return final;
  })().finally(() => {
    clock.clearTimeout(slowTimer);
    // Over: only a command on its way needs its promise. A retry that started meanwhile has its own.
    if (running.get(opId) === handle) {
      running.delete(opId);
      s.endedAt = clock.now();
    }
  });

  const handle: OpHandle = { opId, done };
  running.set(opId, handle);
  return handle;
}

/** Forgets ops that ended long ago (the store keeps the recent ones for the buttons). */
export function forgetOp(opId: string): void {
  opsStore.delete(opId);
  sent.delete(opId);
  running.delete(opId);
}
