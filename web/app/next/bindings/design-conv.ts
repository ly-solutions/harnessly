// The design's chats on the stores (features/designly/design-conv.ts says which one the column shows): the last chat
// the person worked on each design in, kept in the browser so the design opens on its chat at once (which chats are the
// design's is the machines' answer, not the browser's: HRN-675); the first message of a design without a chat, which creates exactly one conversation however many times
// it is pressed; and the message of that create, shown in the column from the moment it is sent until the new chat's
// own feed has it.
import { useEffect, useState } from 'react';
import { createConversation } from '@/next/commands';
import { uuidv7 } from '@/next/core/ids';
import { askVoiceStart } from '@/next/features/voice-live/field';
import { failureText } from '@/next/bindings/outcome';
import { createKeyedStore, useKey } from '@/next/core/store';
import {
  designKey,
  pickDesignConv,
  type IDesignBinding,
  type TDesignConv,
} from '@/next/features/designly/design-conv';
import { recordDesignChat } from '@/next/features/designly/api';
import type { IModelChoice } from '@/next/features/composer/agents';
import type { AttachmentRef, ClientId, ConvId, MachineId } from '@/next/protocol/v2';
import { useConversationList, useConvsAnswered } from '@/next/stores/conversations';
import { goTo, ROUTE, type TRoute } from '@/next/routes/routes';
import { t } from '@/next/i18n';
import { toast } from '@/next/ui/toast';

const STORAGE_KEY = 'hx-next-design-convs';

/** The last chat of each design. */
export const designBindingStore = createKeyedStore<string, IDesignBinding>();

let restored = false;
/** What the browser kept, read once. An older page kept only the last chat, as a bare id; the chats a design was opened
 * from (`seen`) an older page kept are no longer read: opening a design from a chat does not make it the design's. */
const restore = () => {
  if (restored) return;
  restored = true;
  try {
    const raw: unknown = JSON.parse(localStorage.getItem(STORAGE_KEY) ?? 'null');
    if (typeof raw !== 'object' || raw === null) return;
    for (const [k, value] of Object.entries(raw as Record<string, unknown>)) {
      const kept = typeof value === 'string' ? { last: value } : (value as Record<string, unknown>);
      const last = typeof kept?.last === 'string' ? kept.last : null;
      if (last && !designBindingStore.has(k)) designBindingStore.set(k, { id: last, fresh: false });
    }
  } catch {
    // Private mode or a broken value: the designs open on a new chat.
  }
};

const keep = () => {
  const all: Record<string, { last: string }> = {};
  for (const k of designBindingStore.keys()) {
    const id = designBindingStore.get(k)?.id;
    if (id) all[k] = { last: id };
  }
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(all));
  } catch {
    // Full or blocked storage: it lives for this page.
  }
};

/** Makes a chat the design's last one (null: none, the next message starts a new one). */
export const bindDesignConv = (key: string, binding: IDesignBinding | null): void => {
  restore();
  if (binding) designBindingStore.set(key, binding);
  else designBindingStore.delete(key);
  keep();
};

/** The chat bound to a design's key now, read once (not a subscription). */
export const designBound = (key: string): string | null => {
  restore();
  return designBindingStore.get(key)?.id ?? null;
};

/** The design's last chat as this browser keeps it; null without one (or without a design). */
export const useDesignBound = (key: string | null): string | null => {
  restore();
  return useKey(designBindingStore, key ?? '')?.id ?? null;
};

/** Only for tests: forget everything, what the browser kept included. */
export const resetDesignConvs = (): void => {
  for (const k of [...designBindingStore.keys()]) designBindingStore.delete(k);
  for (const k of [...creatingStore.keys()]) creatingStore.delete(k);
  restored = false;
};

/** A design's first message on its way: the create is asked, its conversation not known yet or its feed not read. */
export interface IDesignCreating {
  clientId: ClientId;
  conv: ConvId | null;
}

export const creatingStore = createKeyedStore<string, IDesignCreating>();

export const useDesignCreating = (key: string | null) => useKey(creatingStore, key);

export interface IDesignFirst {
  machine: MachineId;
  /** The design's id in the library. */
  design: string;
  key: string;
  dir: string;
  choice: IModelChoice | null;
  text: string;
  attachments: AttachmentRef[];
  /** The words go back to the field: the machine refused the create. */
  onRefused: (text: string) => void;
  /** Not a design of the library (an app's object): the machine's library does not record the chat. */
  unlisted?: boolean;
  /** The chat has its id (an app turns itself on in it). */
  onCreated?: (conv: ConvId) => void;
  /**
   * The voice button made the chat: it starts without a first message unless the field has words, and its
   * field begins the talk as soon as it is on screen, as on the start page.
   */
  talk?: boolean;
}

/**
 * The design's first message: one conversation in the design's folder, bound to the design the moment the machine
 * names it. A second press while it is being made does nothing (null), so a design never gets two chats from one start.
 * The client id of the message, for its bubble.
 */
export const startDesignConv = ({
  machine,
  design,
  key,
  dir,
  choice,
  text,
  attachments,
  onRefused,
  unlisted = false,
  onCreated,
  talk = false,
}: IDesignFirst): ClientId | null => {
  if (creatingStore.has(key)) return null;
  // A talk with nothing typed has no first message: the chat is made empty and the voice speaks first.
  const silent = talk && text === '' && attachments.length === 0;
  const created = createConversation(machine, {
    where: { cwd: dir },
    provider: choice?.provider ?? 'claude',
    ...(choice?.profile ? { profile: choice.profile } : {}),
    model: choice?.model
      ? {
          id: choice.model,
          effort: choice.effort,
          ...(choice.fast ? { fast: true } : {}),
          ...(choice.permission ? { permission: choice.permission } : {}),
        }
      : null,
    ...(silent ? {} : { first: { text, attachments } }),
  });
  // A silent start has no bubble: its id only holds the column's «being made» until the chat comes.
  const clientId = created.firstClientId ?? (silent ? uuidv7() : null);
  if (!clientId) return null;
  creatingStore.set(key, { clientId, conv: null });
  void created.done.then((st) => {
    if (st.k !== 'failed') return;
    creatingStore.delete(key);
    onRefused(text);
    toast(t('next.newChat.failed'), { tone: 'error', description: failureText(st.failure) });
  });
  void created.conversation.then((id) => {
    if (!id) return;
    // The machine keeps that the chat was started from the design: every machine and page lists it as the design's.
    if (!unlisted) void recordDesignChat(machine, design, id).catch(() => undefined);
    onCreated?.(id);
    bindDesignConv(key, { id, fresh: true });
    creatingStore.patch(key, (have) => have && { ...have, conv: id });
    // The chat's field takes the ask as it comes on screen (voice-live.tsx).
    if (talk) askVoiceStart();
  });
  return clientId;
};

/** The create is over for the column: the new chat's feed shows its message itself. */
export const settleDesignCreating = (key: string): void => creatingStore.delete(key);

export interface IDesignConv {
  picked: TDesignConv;
  /** The person's own pick in the switch: a chat, or null for a new one. It is remembered as the design's last. */
  pick: (id: string | null) => void;
}

/**
 * The design's current chat: the one the person came from (`fromChat`, until they pick another), else the design's
 * last one, else none. Nothing else moves it: not a list read again, not another chat's activity. The chat came from
 * becomes the design's last; a chat made here stops being fresh once the machine's list has it. A pick takes `?chat=`
 * off the address.
 */
export const useDesignConv = (
  machine: MachineId,
  design: string,
  fromChat: string | null,
  /** The screen's address without `?chat=`; a design's own page by default. */
  address?: TRoute,
  /** A chat bound before that is not shown again (a space's). */
  stale: string | null = null,
): IDesignConv => {
  restore();
  const key = designKey(machine, design);
  const kept = useKey(designBindingStore, key) ?? null;
  const bound = kept !== null && kept.id === stale ? null : kept;
  const list = useConversationList(machine);
  const answered = useConvsAnswered(machine);
  // The arrival counts until the person picks: a pick leaves the address as it is but is the one shown.
  const [overridden, setOverridden] = useState<string | null>(null);
  const arrived = fromChat !== null && fromChat !== overridden ? fromChat : null;
  const picked = pickDesignConv({ arrived, bound, list, answered });
  const listed = bound !== null && (list?.some((c) => c.id === bound.id) ?? false);
  const settled = bound !== null && bound.fresh && listed;
  const boundId = bound?.id ?? null;
  useEffect(() => {
    if (arrived !== null && arrived !== boundId) bindDesignConv(key, { id: arrived, fresh: false });
  }, [key, arrived, boundId]);
  useEffect(() => {
    if (settled && boundId) bindDesignConv(key, { id: boundId, fresh: false });
  }, [key, settled, boundId]);
  const pick = (id: string | null) => {
    setOverridden(fromChat);
    // The address stops naming the chat it came from: a reload shows the pick (the design's last chat), not the old one.
    if (fromChat !== null) goTo(address ?? { kind: ROUTE.site, id: design, edit: true }, { replace: true });
    bindDesignConv(key, id === null ? null : { id, fresh: false });
  };
  return { picked, pick };
};
