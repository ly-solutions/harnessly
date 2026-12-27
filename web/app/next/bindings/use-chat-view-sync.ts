// The chat's view goes to the machine and comes back from it (stores/chat-view.ts): what the person arranged on this
// device — the screen, the chat's place, the pane, the feed's place — is sent after a pause (every EXPORT_MS at most,
// so the feed's scrolling is not a write per line), and a newer one that another device sent is put into this device's
// stores as the chats arrive. A machine without the feature, and a chat nobody arranged, send and get nothing.
import { useEffect, useEffectEvent, useRef, useSyncExternalStore } from 'react';
import { setConversationView } from '@/next/commands';
import type { ConvId, Conversation } from '@/next/protocol/v2';
import { ROUTE, type TRoute } from '@/next/routes/routes';
import { screenOf } from '@/next/stores/chat-screen';
import {
  applyView,
  isPlain,
  MAX_KEPT,
  noteSeenAt,
  parseView,
  seenAt,
  viewOf,
  viewSignature,
} from '@/next/stores/chat-view';
import { conversationsStore, useConversation } from '@/next/stores/conversations';
import { onReadsForgotten, readGeneration } from '@/next/stores/kept-reads';
import { hasFeature } from '@/next/stores/machines';
import { chatPaneOf, chatPanes, EMPTY_PANE } from '@/next/stores/pane-state';

/** The longest the page waits before it sends a change of the view. */
export const EXPORT_MS = 2000;

interface SentView {
  machine: string;
  signature: string;
  at: number;
}

// A pane survives a machine being removed. Its file tabs must not become
// the initial view sent to a different machine reusing the conversation id.
function otherMachinePane(id: ConvId, machine: string): boolean {
  const pane = chatPaneOf(id);
  return 'machine' in pane && typeof pane.machine === 'string' && pane.machine !== machine;
}

// Keep at most the working set of the view store. A background snapshot may
// contain thousands of chats, including the one currently on the screen.
function remember(sent: Map<ConvId, SentView>, id: ConvId, value: SentView, active: ConvId | null) {
  sent.delete(id);
  sent.set(id, value);
  if (sent.size <= MAX_KEPT) return;
  for (const key of sent.keys()) {
    if (key !== active) {
      sent.delete(key);
      break;
    }
  }
}

export const useChatViewSync = (route: TRoute) => {
  const conv = (route.kind === ROUTE.chat ? route.id : (screenOf(route)?.conv ?? null)) as ConvId | null;
  const record = useConversation(conv);
  // What the machine has, as this device last saw it: a view equal to it is not sent again.
  const sent = useRef(new Map<ConvId, SentView>());
  const session = useSyncExternalStore(onReadsForgotten, readGeneration, readGeneration);
  const previous = useRef(conv);

  const syncOne = useEffectEvent((c: Conversation | undefined) => {
    if (!c || !c.view || !hasFeature(c.machineId, 'chat-view') || session !== readGeneration()) return;
    const saved = sent.current.get(c.id);
    if (saved && saved.machine !== c.machineId) sent.current.delete(c.id);
    const known = sent.current.get(c.id);
    const missingPane = c.id === conv && chatPaneOf(c.id) === EMPTY_PANE;
    if (!missingPane && known && c.view.at === known.at) return;
    const foreign = otherMachinePane(c.id, c.machineId);
    const seen = foreign ? 0 : Math.max(known?.at ?? 0, seenAt(c.id));
    // A cold pane can have been evicted independently of the view timestamp.
    // Restore it on entry instead of exporting the empty eviction placeholder.
    const restore = missingPane && seen > 0 && c.view.at === seen;
    if (!restore && (c.view.at === seen || (c.id === conv && seen !== 0))) return;
    const view = parseView(c.view);
    if (!view || view.at < seen) return;
    // The chat on screen takes the machine's view only once. Even the first snapshot must not undo a pane edit
    // made before the export timer had a chance to send it (and set seenAt).
    const keepPane = !foreign && c.id === conv && chatPanes.changedHere(c.id);
    if (restore) {
      chatPanes.update(c.id, c.machineId, (pane) => ({ ...pane, ...view.pane, unread: [] }), 'machine');
    } else applyView(c.id, c.machineId, view, { keepPane });
    const applied = viewOf(c.id, c.machineId);
    // The preserved pane is still local: compare the next export with what the machine actually has.
    remember(
      sent.current,
      c.id,
      {
        machine: c.machineId,
        at: view.at,
        signature: viewSignature(keepPane ? { ...applied, pane: view.pane } : applied),
      },
      conv,
    );
  });

  useEffect(() => {
    sent.current.clear();
    for (const c of conversationsStore.values()) syncOne(c);
    return conversationsStore.subscribeAll((changed) => {
      for (const id of changed) {
        const c = conversationsStore.get(id);
        if (c) syncOne(c);
        else sent.current.delete(id);
      }
    });
  }, [session]);

  // Only these two chats have changed their foreground/background rule.
  // The subscription already covers every other change to the list.
  useEffect(() => {
    const left = previous.current;
    previous.current = conv;
    if (left === conv) return;
    if (left) syncOne(conversationsStore.get(left));
    if (conv) syncOne(conversationsStore.get(conv));
  }, [conv]);

  const machine = record?.machineId ?? null;
  useEffect(() => {
    if (!conv || !machine || !hasFeature(machine, 'chat-view')) return;
    const send = () => {
      const current = conversationsStore.get(conv);
      if (session !== readGeneration() || current?.machineId !== machine || otherMachinePane(conv, machine))
        return;
      const view = viewOf(conv, machine);
      const signature = viewSignature(view);
      const known = sent.current.get(conv);
      if (known?.machine === machine && signature === known.signature) return;
      if (known?.machine !== machine && !current.view && isPlain(view)) return;
      const at = Date.now();
      const attempt = { machine, signature, at };
      remember(sent.current, conv, attempt, conv);
      noteSeenAt(conv, at);
      void setConversationView(machine, conv, { ...view, at }).done.then((st) => {
        // Not taken: the next tick sends it again, unless something newer went meanwhile.
        if (
          st.k === 'failed' &&
          st.failure.r !== 'refused' &&
          session === readGeneration() &&
          sent.current.get(conv) === attempt
        )
          sent.current.set(conv, { ...attempt, signature: '' });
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
  }, [conv, machine, session]);
};
