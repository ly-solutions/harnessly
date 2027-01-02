// The project's own shells. Only a user action can create one. Restoring tabs only lists existing shells.
import { pageText } from '@/next/bindings/outcome';
import { loadTerminals, openTerminal } from '@/next/commands/pages';
import type { TTab } from '@/next/features/pane/pane-tabs';
import { t } from '@/next/i18n';
import { netStore } from '@/next/offline/net';
import type { ConvId, MachineId } from '@/next/protocol/v2';
import { connectionStore } from '@/next/stores/connection';
import { hasFeature } from '@/next/stores/machines';
import { chatPaneOf, chatPanes } from '@/next/stores/pane-state';
import { toast } from '@/next/ui/toast';

export const canOpenTerminal = (machine: MachineId): boolean => {
  const connection = connectionStore.get(machine);
  if (!netStore.get().online || connection?.k !== 'live') {
    const denied = connection?.k === 'offline' && connection.cause === 'unauthorized';
    toast(t(denied ? 'next.refuse.forbidden' : 'next.failure.network'), { tone: 'error' });
    return false;
  }
  if (!hasFeature(machine, 'terminal')) {
    toast(t('next.pane.shellFailed'), { tone: 'error' });
    return false;
  }
  return true;
};

const shellTab = (terminal: string): TTab => ({ id: `shell:${terminal}`, kind: 'shell', terminal });

/** Refresh kept tabs without creating or activating a shell, including when a chat opens from history. */
export async function restorePaneShells(machine: MachineId, conv: ConvId, pane: string, retry?: () => void) {
  const ours = new Set(chatPaneOf(pane).tabs.flatMap((x) => (x.kind === 'shell' ? [x.terminal] : [])));
  const res = await loadTerminals(machine, conv);
  if (!('ok' in res)) {
    toast(t('next.load.terminals'), {
      tone: 'error',
      description: pageText(res),
      action: retry ? { label: t('next.load.retry'), onClick: retry } : undefined,
    });
    return false;
  }
  const live = new Set(res.value.map((x) => x.id));
  chatPanes.update(pane, machine, (s) => {
    // Drop dead tabs, keeping shells opened after the request went out.
    const dead = s.tabs.filter((x) => x.kind === 'shell' && ours.has(x.terminal) && !live.has(x.terminal));
    const known = new Set(s.tabs.flatMap((x) => (x.kind === 'shell' ? [x.terminal] : [])));
    const back = res.value.filter((x) => !known.has(x.id)).map((x) => shellTab(x.id));
    if (back.length === 0 && dead.length === 0) return s;
    const tabs = [...back, ...s.tabs.filter((x) => !dead.includes(x))];
    const active = dead.some((x) => x.id === s.active) ? (tabs[0]?.id ?? '') : s.active;
    return { ...s, tabs, active, unread: s.unread.filter((id) => tabs.some((x) => x.id === id)) };
  });
  return true;
}

const opening = new Set<string>();

/** The launcher can add another shell. The chat shortcut reuses a live shell, even before tab restoration. */
export async function openPaneShell(
  machine: MachineId,
  conv: ConvId,
  mode: 'reuse' | 'new',
  pane: string = conv,
  stillCurrent: () => boolean = () => true,
) {
  if (!stillCurrent() || opening.has(pane) || !canOpenTerminal(machine)) return;
  opening.add(pane);
  let dismiss: (() => void) | undefined;
  const slow = setTimeout(() => {
    dismiss = toast(t('next.term.opening'));
  }, 500);
  try {
    if (mode === 'reuse') {
      // A kept tab may have died along with the agent's tmux. Only trust the machine's list.
      if (!(await restorePaneShells(machine, conv, pane)) || !stillCurrent() || !canOpenTerminal(machine))
        return;
      const { tabs, active } = chatPaneOf(pane);
      const shells = tabs.filter((x) => x.kind === 'shell');
      const tab = shells.find((x) => x.id === active) ?? shells.at(-1);
      if (tab) {
        chatPanes.update(pane, machine, (s) => ({
          ...s,
          open: true,
          active: tab.id,
          unread: s.unread.filter((x) => x !== tab.id),
        }));
        return tab.id;
      }
    }
    if (!stillCurrent()) return;
    const res = await openTerminal(machine, conv);
    if (!stillCurrent()) return;
    if (!('ok' in res)) {
      const limit = res.r === 'refused' && res.code === 'conflict';
      toast(limit ? t('next.pane.shellLimit') : t('next.pane.shellFailed'), {
        tone: 'error',
        description: limit ? undefined : pageText(res),
      });
      return;
    }
    chatPanes.update(pane, machine, (s) => {
      const tab = s.tabs.find((x) => x.kind === 'shell' && x.terminal === res.value.id);
      const added = tab ?? shellTab(res.value.id);
      return {
        ...s,
        open: mode === 'reuse' || s.open,
        active: added.id,
        tabs: tab ? s.tabs : [...s.tabs, added],
        unread: s.unread.filter((x) => x !== added.id),
      };
    });
    return shellTab(res.value.id).id;
  } finally {
    clearTimeout(slow);
    dismiss?.();
    opening.delete(pane);
  }
}
