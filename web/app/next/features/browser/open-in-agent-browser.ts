// One browser for the person and the agent: an outside site the person opens in the pane goes to the chat's agent
// browser, as a tab of its own that the agent sees too. The pane switches to that browser and asks it for the tab;
// the browser's view takes the request once its browser is up (agent-browser-view.tsx).
import type { MachineId } from '@/next/protocol/v2';
import { chatPanes } from '@/next/stores/pane-state';
import type { INativeShell } from '@/next/lib/native/native';

/** The pane view's key of the request: the address and when it was asked, so the same address asked again opens again. */
export const OPEN_URL_VIEW = 'browser-open-url';
export const MANAGE_TABS_VIEW = 'browser-manage-tabs';
export const BROWSER_LOCATION_VIEW = 'desktop-browser-location';

export const supportsNativePane = (native: INativeShell | undefined): native is INativeShell =>
  native !== undefined &&
  native.has('browser.pane.open.v2') &&
  native.has('browser.pane.bounds') &&
  native.has('browser.pane.go') &&
  native.has('browser.pane.history') &&
  native.has('browser.pane');

export interface IOpenUrlAsk {
  url: string;
  at: number;
}

export function openInAgentBrowser(machine: MachineId, conv: string, url: string) {
  chatPanes.update(conv, machine, (pane) => {
    const existing = pane.tabs.find((tab) => tab.kind === 'agent-browser');
    const id = existing?.id ?? 'agent-browser';
    const ask: IOpenUrlAsk = { url, at: Date.now() };
    return {
      ...pane,
      open: true,
      active: id,
      tabs: existing ? pane.tabs : [...pane.tabs, { id, kind: 'agent-browser' }],
      unread: pane.unread.filter((tab) => tab !== id),
      view: { ...pane.view, [OPEN_URL_VIEW]: ask },
    };
  });
}

/** Opens the chat's agent browser tab in the right pane without changing its current page. */
export function focusAgentBrowser(machine: MachineId, conv: string, manageTabs = false) {
  chatPanes.update(conv, machine, (pane) => {
    const existing = pane.tabs.find((tab) => tab.kind === 'agent-browser');
    const id = existing?.id ?? 'agent-browser';
    return {
      ...pane,
      open: true,
      active: id,
      tabs: existing ? pane.tabs : [...pane.tabs, { id, kind: 'agent-browser' }],
      view: manageTabs
        ? {
            ...pane.view,
            [BROWSER_LOCATION_VIEW]: 'machine',
            [MANAGE_TABS_VIEW]: true,
            [OPEN_URL_VIEW]: null,
          }
        : pane.view,
      unread: pane.unread.filter((tab) => tab !== id),
    };
  });
}
