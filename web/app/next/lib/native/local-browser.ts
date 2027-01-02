// Desktop owns the device and the gesture. A warm link only helps with latency;
// the prompt gets its device from this submission's confirmed grant.
import { useCallback, useLayoutEffect, useRef } from 'react';
import { nativeShellNow, type INativeShell } from '@/next/lib/native/native';
import { toast } from '@/next/ui/toast';
import { t } from '@/next/i18n';
import { controlCommand } from '@/next/bindings/control-words';
import { hasFeature } from '@/next/stores/machines';
import { draftsStore, NEW_CHAT } from '@/next/stores/drafts';
import { readGeneration } from '@/next/stores/kept-reads';
import type { ConvId, DesktopOrigin } from '@/next/protocol/v2';

interface IReply {
  ok: boolean;
  device?: string;
  hint?: string;
  error?: string;
  computer?: boolean;
}
type Attach = (text: string) => { text: string; desktop?: DesktopOrigin };
export const plainPrompt: Attach = (text) => ({ text });
const DEVICE_RE = /^dv_[A-Za-z0-9]{6,64}$/;

let watched: INativeShell | undefined;
let readyAllow = false;
let remote = false;
let warm: { machine: string; computer: boolean } | null = null;
let preparing: { machine: string; at: number } | null = null;
function watch(native: INativeShell) {
  if (watched === native) return;
  watched = native;
  warm = preparing = null;
  readyAllow = remote = false;
  let received = false;
  function state(value: unknown) {
    if (native !== watched || !value || typeof value !== 'object') return;
    received = true;
    readyAllow = 'localAllowReady' in value && value.localAllowReady === true;
    remote = 'browser' in value && value.browser === 'remote';
    if (remote) warm = preparing = null;
  }
  if (native.has('desktop.state')) native.on('desktop.state', state);
  if (native.has('desktop.call'))
    void native
      .call('desktop.call', { op: 'state', args: {} })
      .then((value) => {
        if (!received) state(value);
      })
      .catch(() => {});
  if (native.has('browser.local.state'))
    native.on('browser.local.state', () => {
      // Includes changes of tools on the same machine (e.g. Control got its rights).
      if (native === watched) warm = null;
    });
}

function remember(machine: string, reply: IReply, modern: boolean) {
  warm = reply.ok
    ? {
        machine,
        computer: modern ? reply.computer === true : !!reply.hint?.includes('computer_task'),
      }
    : null;
}

export const prepareLocalBrowser = (machine: string | null): void => {
  const native = nativeShellNow();
  if (!machine || !native?.has('browser.local.prepare')) return;
  watch(native);
  if (
    remote ||
    warm?.machine === machine ||
    (preparing?.machine === machine && Date.now() - preparing.at < 20_000)
  )
    return;
  const ticket = (preparing = { machine, at: Date.now() });
  const generation = readGeneration();
  void native
    .call('browser.local.prepare', { machine })
    .then((answer) => {
      if (preparing === ticket && generation === readGeneration()) remember(machine, answer, readyAllow);
    })
    .catch(() => {})
    .finally(() => {
      if (preparing === ticket) preparing = null;
    });
};

export const localComputerLinked = (machine: string): boolean => warm?.machine === machine && warm.computer;

async function authorize(
  native: INativeShell,
  machine: string,
  chat: ConvId | null,
  current: () => boolean,
  requireComputer: boolean,
): Promise<Attach | null> {
  let modern = readyAllow;
  // Call both in the gesture turn. A modern shell waits for this very link
  // inside allow and checks focus and the original document again afterwards.
  const params = { machine, chat, ...(requireComputer ? { requireComputer: true } : {}) };
  const prepare = native.call('browser.local.prepare', { machine });
  let reply: IReply;
  if (modern) {
    const [, grant] = await Promise.all([prepare, native.call('browser.local.allow', params)]);
    reply = grant;
  } else {
    // Older versions check the age of the gesture on arrival and have no
    // pending allow. Never call them after cancellation or the short deadline.
    reply = await prepare;
    if (!current()) return null;
    if (reply.ok) {
      if (requireComputer && !reply.hint?.includes('computer_task')) return null;
      const grant: IReply = await native.call('browser.local.allow', params);
      if (!grant.ok) return null;
      if (grant.hint) {
        reply = grant;
        modern = true;
      }
    }
  }
  if (!current()) return null;
  if (!reply.ok) return reply.error === 'off' && !requireComputer ? plainPrompt : null;
  if (typeof reply.hint !== 'string' || !reply.hint.trim()) return null;
  const hint = reply.hint.trim();
  const device = typeof reply.device === 'string' && DEVICE_RE.test(reply.device) ? reply.device : '';
  if (modern && !device) return null;
  remember(machine, reply, modern);
  const computer = modern ? reply.computer === true : hint.includes('computer_task');
  if (requireComputer && !computer) return null;
  return device && hasFeature(machine, 'desktop-origin')
    ? (text) => ({ text, desktop: { device, ...(computer ? { computer: true } : {}) } })
    : (text) => ({ text: text + '\n\n' + hint });
}

interface IAttempt {
  cancel: () => void;
  waiting: boolean;
  current: () => boolean;
}

/** No wait in a plain browser. For local Desktop wait before moving the
 * composer to its starting screen or taking its draft and attachments. */
export function useLocalBrowserAhead(machine: string | null, chat: ConvId | null, scope: string) {
  const attempt = useRef<IAttempt | null>(null);
  useLayoutEffect(() => {
    if (!machine) return;
    prepareLocalBrowser(machine);
    const onInput = (event: Event) => {
      const target = event.target;
      if (target instanceof HTMLElement && target.closest('.hx-composer')) prepareLocalBrowser(machine);
    };
    document.addEventListener('input', onInput, true);
    return () => {
      document.removeEventListener('input', onInput, true);
      attempt.current?.cancel();
    };
  }, [machine, chat, scope]);

  return useCallback(
    (text: string, multiple = false, offline = false): Promise<Attach | null> | null => {
      const old = attempt.current;
      if (old?.waiting && old.current()) return Promise.resolve(null);
      old?.cancel();
      const native = nativeShellNow();
      if (!machine || !text.trim() || text.trimStart().startsWith('/') || !native) return null;
      const requireComputer = native.has('desktop.control') && controlCommand(text)?.kind === 'computer';
      const capable = native.has('browser.local.prepare') && native.has('browser.local.allow');
      if (!capable && !requireComputer) return null;
      watch(native);
      if ((remote || offline) && !requireComputer) return null;

      const generation = readGeneration(),
        page = location.href,
        key = chat ?? NEW_CHAT;
      const draft = draftsStore.get(key);
      return new Promise((resolve) => {
        let dismiss: (() => void) | undefined;
        let timer: ReturnType<typeof setTimeout>;
        const ticket: IAttempt = {
          waiting: true,
          cancel: () => finish(null),
          current: () =>
            attempt.current === ticket &&
            generation === readGeneration() &&
            page === location.href &&
            draftsStore.get(key) === draft &&
            nativeShellNow() === native,
        };
        attempt.current = ticket;
        const unsubscribe = draftsStore.subscribeKey(key, () => {
          if (!ticket.current()) ticket.cancel();
        });
        const pending = setTimeout(() => {
          if (ticket.current()) dismiss = toast(t('next.localBrowser.pending'), { tone: 'info', ms: 17000 });
        }, 700);
        function cleanup() {
          clearTimeout(pending);
          clearTimeout(timer);
          dismiss?.();
        }
        function finish(result: Attach | null) {
          if (attempt.current !== ticket) return;
          const valid = ticket.current();
          attempt.current = null;
          unsubscribe();
          cleanup();
          resolve(valid ? result : null);
        }
        function unavailable() {
          if (!ticket.current()) return ticket.cancel();
          if (!ticket.waiting) return;
          ticket.waiting = false;
          cleanup();
          timer = setTimeout(ticket.cancel, 10000);
          if (requireComputer) {
            dismiss = toast(t('next.localBrowser.computer'), {
              tone: 'warning',
              action: {
                label: t('next.localBrowser.setup'),
                onClick: () => {
                  if (!ticket.current()) return ticket.cancel();
                  ticket.cancel();
                  void native
                    ?.call('desktop.call', { op: 'control.options', args: { page: 'device' } })
                    .catch(() => toast(t('next.desktopSidebar.callFailed'), { tone: 'error' }));
                },
              },
            });
            return;
          }
          dismiss = toast(t(multiple ? 'next.localBrowser.multiple' : 'next.localBrowser.failed'), {
            tone: 'warning',
            action: { label: t('next.localBrowser.without'), onClick: () => finish(plainPrompt) },
          });
        }
        // A single short-lived new-chat grant cannot authorize a fan-out.
        if (multiple || !capable || remote || offline) return unavailable();
        timer = setTimeout(unavailable, readyAllow ? 17000 : 2500);
        preparing = null;
        void authorize(native, machine, chat, () => ticket.waiting && ticket.current(), requireComputer).then(
          (result) => {
            if (ticket.waiting) {
              if (result) finish(result);
              else unavailable();
            }
          },
          unavailable,
        );
      });
    },
    [machine, chat],
  );
}
