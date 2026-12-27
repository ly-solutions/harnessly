// The chat page can also offer a separate project shell when the agent no longer has a terminal.
import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from 'react';
import { canOpenTerminal, openPaneShell } from '@/next/bindings/pane-shell';
import { terminalRuns } from '@/next/bindings/shell-model';
import type { ChatTerminal } from '@/next/features/chat/types';
import { useOffline } from '@/next/offline/net';
import { useConnection } from '@/next/stores/connection';
import { chatPanes, useChatPane } from '@/next/stores/pane-state';
import { uuidv7 } from '@/next/core/ids';
import { machineApi } from '@/next/core/net/machine';
import { useMachine } from '@/next/stores/machines';
import type { Conversation, ConvId, MachineId } from '@/next/protocol/v2';
import { t } from '@/next/i18n';

// xterm is the heaviest part of the page: it comes after the chat, the panel is folded until ⌃` anyway.
const AgentTerminal = lazy(() => import('@/next/features/terminal/agent-terminal'));

/** One id per page: the runtime keeps one socket per client and terminal, a reopened panel replaces its own. */
export const CLIENT_ID = uuidv7();

// Only an explicit opening can take focus, once. Never grab it from a field
// the person clicked while xterm loaded, or on an automatic reconnect.
function focusOnRequest() {
  let origin = document.activeElement;
  return () => {
    const target = origin;
    origin = null;
    return target !== null && (document.activeElement === target || document.activeElement === document.body);
  };
}

export const useAgentTerminal = (conv: Conversation | null, withProjectShell = false) => {
  const [panelFor, setPanelFor] = useState<{
    id: ConvId;
    machine: MachineId;
    open: boolean;
    takeFocus: () => boolean;
  } | null>(null);
  const machine = conv?.machineId ?? null;
  const convId = conv?.id ?? null;
  const connection = useConnection(machine);
  const offline = useOffline();
  const available = useMachine(machine)?.features.includes('terminal') === true;
  const agent = available && !!conv && terminalRuns(conv);
  const connected = agent && !offline && connection?.k === 'live';
  // Keep the user's choice through a transient connection gap. A different
  // chat, a lost session or revoked access must never reopen that panel.
  const ownsPanel =
    agent &&
    panelFor?.id === convId &&
    panelFor?.machine === machine &&
    !(connection?.k === 'offline' && connection.cause === 'unauthorized');
  if (panelFor && !ownsPanel) setPanelFor(null);
  const shown = connected && ownsPanel && !!panelFor?.open;
  const fold = useCallback(() => setPanelFor((prev) => prev && { ...prev, open: false }), []);
  const target = useMemo<ChatTerminal | undefined>(() => {
    if (!available || !machine || !convId) return undefined;
    if (agent)
      return {
        kind: 'agent',
        open: () => {
          if (canOpenTerminal(machine)) {
            const takeFocus = focusOnRequest();
            setPanelFor((prev) =>
              prev?.open && prev.machine === machine && prev.id === convId
                ? prev
                : { id: convId, machine, open: true, takeFocus },
            );
          }
        },
      };
    if (withProjectShell)
      return { kind: 'project', open: () => void openPaneShell(machine, convId, 'reuse') };
  }, [available, machine, convId, agent, withProjectShell]);

  const project = target?.kind === 'project';
  const pane = useChatPane(project ? convId : null);
  const shellShown = pane.open && pane.tabs.some((x) => x.id === pane.active && x.kind === 'shell');
  const toggle = useCallback(() => {
    if (shown) fold();
    else if (shellShown && convId) chatPanes.update(convId, machine, (state) => ({ ...state, open: false }));
    else target?.open();
  }, [target, shown, shellShown, convId, machine, fold]);

  useEffect(() => {
    if (!target) return;
    const onKey = (event: KeyboardEvent) => {
      if (event.ctrlKey && !event.metaKey && !event.altKey && event.key === '`') {
        event.preventDefault();
        if (!event.repeat) toggle();
      }
    };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [target, toggle]);

  const header = target ? { open: shown || shellShown, project, onToggle: toggle } : null;
  const panel = conv && ownsPanel && (
    <Suspense fallback={shown ? <span role="status">{t('next.term.opening')}</span> : null}>
      <AgentTerminal
        key={`term:${conv.id}`}
        open={shown}
        takeFocus={panelFor?.takeFocus}
        url={machineApi(conv.machineId).ws(
          `/terminal?conversation=${encodeURIComponent(conv.id)}&clientId=${CLIENT_ID}`,
        )}
        cwd={conv.cwd}
        title={conv.title}
        provider={conv.provider}
        model={conv.model?.id}
        onClose={fold}
      />
    </Suspense>
  );
  // Permission gates and automatic pane requests may only reveal the live agent.
  const reveal = target?.kind === 'agent' ? target.open : null;
  return { header, panel, reveal, target };
};
