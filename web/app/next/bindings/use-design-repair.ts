import { useEffect, useRef, useState } from 'react';
import { sendMessage } from '@/next/commands';
import { t } from '@/next/i18n';
import type { ClientId, ConvId, MachineId } from '@/next/protocol/v2';
import { useConversation } from '@/next/stores/conversations';
import { useKey } from '@/next/core/store';
import { machineNow } from '@/next/core/clock';
import { key, turnStore, entryStore } from '@/next/stores/conversation';
import { useMessage } from '@/next/stores/messages';

// Only the editor that saw this turn write this page can ask for one follow-up.
// Never forward frame-supplied errors, URLs or stacks without a human click.
export function useDesignRepair(
  machine: MachineId,
  conv: ConvId | null,
  design: string,
  page: string | null,
) {
  const chat = useConversation(conv);
  const last = chat?.lastTurn;
  const row = conv && last ? key(conv, last.id) : null;
  const turn = useKey(turnStore, row)?.turn;
  const prompt = useKey(entryStore, row);
  const observed = useRef<string | null>(null);
  const [broken, onBlockingIssue] = useState<string | null>(null);
  const [attempt, setAttempt] = useState<{ target: string; id: ClientId } | null>(null);
  const target = JSON.stringify([machine, conv, design, page]);
  const state = useMessage(attempt?.target === target ? attempt.id : null)?.state.k;
  const active = chat?.state.k === 'working' ? chat.state.turnId : null;
  const text = t('next.site.loadIssue.repairAsk');
  useEffect(() => {
    if (!conv) {
      observed.current = null;
      return;
    }
    if (active) observed.current = JSON.stringify([conv, active]);
    if (
      !page ||
      broken !== page ||
      chat?.state.k !== 'ready' ||
      chat.queue.count ||
      chat.gate ||
      last?.status !== 'done' ||
      turn?.status !== 'done' ||
      observed.current !== JSON.stringify([conv, last.id]) ||
      prompt?.t !== 'user' ||
      prompt.text.startsWith(text) ||
      !turn.outputs?.some((o) => o.kind === 'design' && o.ref === design && o.pages?.includes(page))
    )
      return;
    // Allow a hot reload to clear a transient failure before starting another turn.
    const timer = window.setTimeout(() => {
      const lock = 'hx-sinopia-repair:' + machine + ':' + conv;
      try {
        if (!last.endedAt || Math.abs(machineNow(machine) - last.endedAt) > 60000) return;
        const recent = localStorage.getItem(lock);
        if (recent && Date.now() - Number(recent) < 120000) return;
        localStorage.setItem(lock, String(Date.now()));
      } catch {
        return;
      }
      observed.current = null;
      setAttempt({ target, id: sendMessage(machine, { conversationId: conv, text, mode: 'queue' }) });
    }, 1200);
    return () => window.clearTimeout(timer);
  }, [conv, machine, active, chat, broken, page, last, turn, prompt, text, design, target]);
  const repair: 'sending' | 'working' | 'undelivered' | undefined =
    state === 'in-turn'
      ? 'working'
      : state === 'failed' || state === 'cancelled'
        ? 'undelivered'
        : state && state !== 'done'
          ? 'sending'
          : undefined;
  return { onBlockingIssue, repair } as const;
}
