import { useEffect, useRef, useState } from 'react';
import { nativeShell } from '@/next/lib/native/native';
import type { ConvId } from '@/next/protocol/v2';
import { useFeed, useGates, type GatesView } from '@/next/stores/conversation';
import { draftText, setDraftText } from '@/next/stores/drafts';

interface GateDraft {
  machine: string;
  chat: string;
  gate: string;
  item: number;
  option: string;
}

export const gateDraftOf = (url: URL): GateDraft | null => {
  const values = new URLSearchParams(url.hash.slice(1));
  const gate = values.get('hlGateDraft') ?? '';
  const item = values.get('hlGateItem') ?? '';
  const option = values.get('hlGateOption') ?? '';
  const target = /^agent:([\w-]{1,256}):([\w-]{1,256})$/.exec(url.searchParams.get('c') ?? '');
  if (
    !target ||
    !/^[qp]:[\w:.-]{1,254}$/.test(gate) ||
    !/^[0-3]$/.test(item) ||
    !/^[\w:.-]{1,128}$/.test(option)
  ) {
    return null;
  }
  return { machine: target[1], chat: target[2], gate, item: Number(item), option };
};

export const gateDraftLabel = (gates: GatesView, draft: GateDraft): string => {
  if (draft.gate.startsWith('q:')) {
    if (!/^[0-7]$/.test(draft.option)) return '';
    const question = gates.questions.find((q) => q.id === draft.gate && q.state.k === 'open');
    return question?.items[draft.item]?.options[Number(draft.option)]?.label ?? '';
  }
  if (draft.item !== 0) return '';
  const permission = gates.permissions.find((p) => p.id === draft.gate && p.state.k === 'open');
  return permission?.options.find((o) => o.id === draft.option)?.label ?? '';
};

// The native link carries identifiers only. Resolve the words from this chat's live
// gate and seed its ordinary draft. The user still decides what to send or approve.
export const useDesktopGateDraft = (chat: ConvId | null): void => {
  const [pending, setPending] = useState<GateDraft | null>(null);
  const consumed = useRef<GateDraft | null>(null);
  const gates = useGates(chat);
  const feed = useFeed(chat);

  useEffect(() => {
    let disposed = false;
    const take = () => {
      const url = new URL(window.location.href);
      const draft = gateDraftOf(url);
      if (!draft) return;
      url.hash = '';
      window.history.replaceState(window.history.state, '', url.href);
      setPending(draft);
    };
    void nativeShell().then((native) => {
      if (disposed || !native) return;
      window.addEventListener('hashchange', take);
      take();
    });
    return () => {
      disposed = true;
      window.removeEventListener('hashchange', take);
    };
  }, []);

  useEffect(() => {
    if (
      !pending ||
      pending === consumed.current ||
      chat === null ||
      chat !== pending.chat ||
      feed?.source !== 'live' ||
      feed.machineId !== pending.machine
    )
      return;
    consumed.current = pending;
    const label = gateDraftLabel(gates, pending);
    if (!label) return;
    const before = draftText(chat);
    if (!before || !before.split('\n').includes(label)) {
      setDraftText(chat, before ? before + '\n\n' + label : label);
    }
  }, [chat, feed, gates, pending]);
};
