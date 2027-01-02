import { createConversation, renameConversation } from '@/next/commands';
import { firstChoice, launchModel } from '@/next/features/composer/agents';
import { isOwnOnlineMachine, mergeFleetAgents } from '@/next/features/composer/fleet-agents';
import { readLastChoice, startChoice } from '@/next/features/composer/start-choice';
import { startFolder } from '@/next/bindings/home-composer';
import { sendControlText } from '@/next/bindings/desktop-commands';
import type { ConvId, Conversation, MachineId, Provider } from '@/next/protocol/v2';
import { conversationsByActivity, conversationsStore } from '@/next/stores/conversations';
import { machinesStore } from '@/next/stores/machines';

export const CONTROL_CHAT_TITLE = 'Управление';
export const CONTROL_CHAT_KEY = 'hx-desktop-control-chat';

const normalized = (value: string) => value.trim().toLowerCase();

function rememberControlChat(id: ConvId) {
  try {
    localStorage.setItem(CONTROL_CHAT_KEY, id);
  } catch {
    // Storage may be unavailable in restricted contexts.
  }
}

function readControlChatId(): ConvId | null {
  try {
    const id = localStorage.getItem(CONTROL_CHAT_KEY);
    return id && id.trim() ? (id.trim() as ConvId) : null;
  } catch {
    return null;
  }
}

export function findControlChat(preferredMachine: MachineId | null): Conversation | null {
  const saved = readControlChatId();
  if (saved) {
    const existing = conversationsStore.get(saved);
    if (existing && !existing.test) return existing;
  }
  const all = conversationsByActivity().filter(
    (c) => !c.test && normalized(c.title) === normalized(CONTROL_CHAT_TITLE),
  );
  if (!all.length) return null;
  const onHome = preferredMachine ? all.find((c) => c.machineId === preferredMachine) : undefined;
  const match = onHome ?? all[0];
  rememberControlChat(match.id);
  return match;
}

function pickLaunchTarget(preferredMachine: MachineId | null): {
  machine: MachineId;
  provider: Provider;
  profile?: string;
  model: ReturnType<typeof launchModel> | null;
} | null {
  const views = [...machinesStore.values()];
  const primary =
    preferredMachine ?? views.find(isOwnOnlineMachine)?.machine.id ?? views[0]?.machine.id ?? null;
  if (!primary) return null;
  const fleet = mergeFleetAgents(primary, views, true);
  const ready = fleet.agents.filter((a) => a.available);
  const last = readLastChoice();
  const choice =
    startChoice({ ready, picked: null, settings: {}, last }) ?? (ready[0] ? firstChoice(ready[0]) : null);
  const owner = fleet.machineFor(choice) ?? primary;
  if (!choice) {
    return { machine: owner, provider: last?.provider ?? 'codex', model: null };
  }
  return {
    machine: owner,
    provider: choice.provider,
    ...(choice.profile ? { profile: choice.profile } : {}),
    model: choice.model ? launchModel({ ...choice, model: choice.model }) : null,
  };
}

let creating: Promise<ConvId | null> | null = null;

export interface ControlSendResult {
  chat: ConvId;
  turn?: string;
  created: boolean;
}

/**
 * Routes a global Control panel prompt into the dedicated persistent «Управление» chat,
 * reusing an existing one or creating it automatically on the first command.
 */
export async function sendToControlChat(
  text: string,
  preferredMachine: MachineId | null,
): Promise<ControlSendResult | null> {
  const trimmed = text.trim();
  if (!trimmed) return null;

  if (creating) {
    const id = await creating;
    if (id) {
      const conv = conversationsStore.get(id);
      if (conv && !conv.test && sendControlText(conv.id, conv.machineId, trimmed)) {
        return { chat: conv.id, turn: conv.lastTurn?.id, created: false };
      }
    }
  }

  const existing = findControlChat(preferredMachine);
  if (existing && sendControlText(existing.id, existing.machineId, trimmed)) {
    return { chat: existing.id, turn: existing.lastTurn?.id, created: false };
  }

  const launch = pickLaunchTarget(preferredMachine);
  if (!launch) return null;

  const folder = startFolder(conversationsByActivity(), launch.machine) ?? '';
  const handle = createConversation(launch.machine, {
    where: { cwd: folder },
    provider: launch.provider,
    ...(launch.profile ? { profile: launch.profile } : {}),
    model: launch.model,
    first: { text: trimmed },
  });

  const pending = handle.conversation;
  creating = pending;
  try {
    const convId = await pending;
    if (!convId) return null;
    rememberControlChat(convId);
    renameConversation(launch.machine, convId, CONTROL_CHAT_TITLE);
    return { chat: convId, created: true };
  } finally {
    if (creating === pending) creating = null;
  }
}
