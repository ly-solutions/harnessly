// The chat's view goes to the machine and comes back from it (stores/chat-view.ts): what the person arranged on this
// device — the screen, the chat's place, the pane, the feed's place — is sent after a pause (every EXPORT_MS at most,
// so the feed's scrolling is not a write per line), and a newer one that another device sent is put into this device's
// stores as the chats arrive. A machine without the feature, and a chat nobody arranged, send and get nothing.
import { useEffect, useEffectEvent, useRef } from 'react';
import { setConversationView } from '@/next/commands';
import type { ConvId, Conversation } from '@/next/protocol/v2';
import { ROUTE, type TRoute } from '@/next/routes/routes';
import { screenOf } from '@/next/stores/chat-screen';
import {
  applyView,
  isPlain,
  noteSeenAt,
  parseView,
  seenAt,
  viewOf,
  viewSignature,
} from '@/next/stores/chat-view';
import { conversationsStore, useConversation } from '@/next/stores/conversations';
import { hasFeature } from '@/next/stores/machines';
import { chatPanes } from '@/next/stores/pane-state';

/** The longest the page waits before it sends a change of the view. */
export const EXPORT_MS = 2000;

export const useChatViewSync = (route: TRoute) => {
  const conv = (route.kind === ROUTE.chat ? route.id : (screenOf(route)?.conv ?? null)) as ConvId | null;
  const record = useConversation(conv);
  // What the machine has, as this device last saw it: a view equal to it is not sent again.
  const sent = useRef(new Map<string, string>());
  const keptRef = useRef<Record<string, unknown> | undefined>(undefined);

  const syncOne = useEffectEvent((c: Conversation | undefined) => {
    if (!c || !c.view || !hasFeature(c.machineId, 'chat-view')) return;
    const view = parseView(c.view);
    const seen = seenAt(c.id);
    if (!view || view.at <= seen) return;
    // The chat on screen takes the machine's view only once. Even the first snapshot must not undo a pane edit
    // made before the export timer had a chance to send it (and set seenAt).
    if (c.id === conv && seen !== 0) return;
    const keepPane = c.id === conv && chatPanes.changedHere(c.id);
    applyView(c.id, c.machineId, view, { keepPane });
    const applied = viewOf(c.id);
    // The preserved pane is still local: compare the next export with what the machine actually has.
    sent.current.set(c.id, viewSignature(keepPane ? { ...applied, pane: view.pane } : applied));
  });

  useEffect(() => {
    for (const c of conversationsStore.values()) syncOne(c);
    return conversationsStore.subscribeAll((changed) => {
      for (const id of changed) syncOne(conversationsStore.get(id));
    });
  }, [conv]);

  const machine = record?.machineId ?? null;
  const kept = record?.view;
  useEffect(() => {
    keptRef.current = kept;
  }, [kept]);
  useEffect(() => {
    if (!conv || !machine || !hasFeature(machine, 'chat-view')) return;
    const send = () => {
      const view = viewOf(conv);
      const signature = viewSignature(view);
      const known = sent.current.get(conv);
      if (signature === known) return;
      if (known === undefined && !keptRef.current && isPlain(view)) return;
      sent.current.set(conv, signature);
      const at = Date.now();
      noteSeenAt(conv, at);
      void setConversationView(machine, conv, { ...view, at }).done.then((st) => {
        // Not taken: the next tick sends it again, unless something newer went meanwhile.
        if (st.k === 'failed' && st.failure.r !== 'refused' && sent.current.get(conv) === signature)
          sent.current.set(conv, '');
      });
    };
    const timer = window.setInterval(send, EXPORT_MS);
    window.addEventListener('pagehide', send);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener('pagehide', send);
      // A quick tab switch can precede the first export tick. Record the outgoing pane before the
      // next screen imports a delayed view for this now-background chat. Never write after sign-out.
      if (chatPanes.changedHere(conv) && conversationsStore.get(conv)?.machineId === machine) send();
    };
  }, [conv, machine]);
};
