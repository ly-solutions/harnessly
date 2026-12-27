// Harnessly Desktop's browser of this computer for the agents (its setting «Браузер агента: этот компьютер»). The
// desktop links it to the page's server for a machine as the person starts writing (browser.local.prepare, behind
// their gesture), and every prompt sent then names it to the agent, its chat let in by browser.local.allow. A machine
// with the feature desktop-origin takes the device aside (send.desktop): its chat's hooks tell the agent one line and
// hold its browser calls to the rules, nothing goes into the person's words. An older machine gets the desktop's hint
// under the text, as before. A new chat's first prompt goes the same way: its chat is let in as it first calls. In a
// browser, or with the setting off, nothing here does a thing.
import { useEffect } from 'react';
import { nativeShell, nativeShellNow } from '@/next/lib/native/native';
import { toast } from '@/next/ui/toast';
import { t } from '@/next/i18n';
import { hasFeature } from '@/next/stores/machines';
import type { DesktopOrigin } from '@/next/protocol/v2';

interface ILink {
  machine: string;
  hint: string;
  /** The desktop's device id, as its answer names it; "" from a desktop too old to say it. */
  device: string;
  /** The agents may control this computer too (computer_task): the chat's live session is readied ahead. */
  computer: boolean;
}

let link: ILink | null = null;
let asking: { machine: string; at: number } | null = null;
let lastError: { machine: string; text: string } | null = null;
let watching = false;

/** A device id as Harnessly Desktop names itself (internal/desktoporigin.DeviceRe). */
const DEVICE_RE = /^dv_[A-Za-z0-9]{6,64}$/;

/** The refusals that are no news to the person: the setting is off, the window is not in front, no gesture yet. */
const QUIET = new Set(['off', 'not in front', 'no gesture']);

const watch = () => {
  if (watching) return;
  watching = true;
  void nativeShell().then((native) => {
    if (!native?.has('browser.local.state')) return;
    native.on('browser.local.state', (payload) => {
      const machine = (payload as { machine?: unknown }).machine;
      if (typeof machine !== 'string' || machine !== link?.machine) link = null;
    });
  });
};

/** Links the browser of this computer for a machine, unless it is linked or being linked. */
export const prepareLocalBrowser = (machine: string | null): void => {
  const native = nativeShellNow();
  if (!machine || !native?.has('browser.local.prepare')) return;
  watch();
  if (link?.machine === machine) return;
  if (asking?.machine === machine && Date.now() - asking.at < 20_000) return;
  asking = { machine, at: Date.now() };
  native
    .call('browser.local.prepare', { machine })
    .then((answer) => {
      if (asking?.machine === machine) asking = null;
      if (answer.ok && typeof answer.hint === 'string' && answer.hint.trim()) {
        // The hint names computer_task exactly when the agents may control this computer (Harnessly Desktop writes it).
        const hint = answer.hint.trim();
        const device =
          typeof answer.device === 'string' && DEVICE_RE.test(answer.device) ? answer.device : '';
        link = { machine, hint, device, computer: hint.includes('computer_task') };
        lastError = null;
      } else if (answer.error && !QUIET.has(answer.error)) lastError = { machine, text: answer.error };
    })
    .catch(() => {
      if (asking?.machine === machine) asking = null;
    });
};

/** This computer is linked for the machine and its agents may control it. */
export const localComputerLinked = (machine: string): boolean => link?.machine === machine && link.computer;

/** A prompt as it goes: its text, and the desktop it was written from when the machine takes it aside. */
export interface LocalBrowserPrompt {
  text: string;
  desktop?: DesktopOrigin;
}

/**
 * The prompt as it goes: with the browser of this computer when it is linked for the machine, its chat let in (null:
 * the new chat this prompt makes). A machine with desktop-origin gets the device aside and the text as written; an
 * older one the hint under the text. Not linked, it goes as written, and the person is told why.
 */
export const withLocalBrowser = (machine: string, chat: string | null, text: string): LocalBrowserPrompt => {
  const native = nativeShellNow();
  // A command («/clear») is the agent's own, not a prompt: nothing goes with it.
  if (!native?.has('browser.local.allow') || text.trimStart().startsWith('/')) return { text };
  if (link?.machine === machine) {
    void native.call('browser.local.allow', { machine, chat }).catch(() => undefined);
    if (link.device && hasFeature(machine, 'desktop-origin'))
      return { text, desktop: { device: link.device, ...(link.computer ? { computer: true } : {}) } };
    return { text: `${text}\n\n${link.hint}` };
  }
  if (asking?.machine === machine) toast(t('next.localBrowser.pending'), { tone: 'info' });
  else if (lastError?.machine === machine)
    toast(t('next.localBrowser.failed', { reason: lastError.text }), { tone: 'info' });
  return { text };
};

/** The field of a prompt to this machine: typing in it (or opening it by a click) links the browser ahead. */
export const useLocalBrowserAhead = (machine: string | null): void => {
  useEffect(() => {
    if (!machine || !nativeShellNow()?.has('browser.local.prepare')) return;
    prepareLocalBrowser(machine);
    const onInput = (event: Event) => {
      const target = event.target;
      if (target instanceof HTMLElement && target.closest('.hx-composer')) prepareLocalBrowser(machine);
    };
    document.addEventListener('input', onInput, true);
    return () => document.removeEventListener('input', onInput, true);
  }, [machine]);
};
