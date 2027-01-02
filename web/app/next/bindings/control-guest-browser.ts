import { runCommand } from '@/next/commands/run';
import { uuidv7 } from '@/next/core/ids';
import { connectionStore } from '@/next/stores/connection';
import { conversationsStore } from '@/next/stores/conversations';
import { hasFeature } from '@/next/stores/machines';
import type { ConvId, MachineId } from '@/next/protocol/v2';
import type { NativeEvents } from '@/next/lib/native/schema.gen';
import { controlCommand } from './control-words';

const pending = new Set<ConvId>();
const isOrigin = (value: string) => {
  try {
    return new URL(value).origin === value;
  } catch {
    return false;
  }
};

// The native side started the guest after a local click. Never attach the personal
// computer, re-interpret a shell shortcut or park this command in the offline outbox.
export async function queueGuestBrowser(
  chat: ConvId,
  machine: MachineId,
  event: NativeEvents['desktop.control'],
): Promise<boolean> {
  const { text, device, origin } = event;
  const c = conversationsStore.get(chat);
  if (
    !c ||
    c.test ||
    c.machineId !== machine ||
    c.id !== event.chat ||
    machine !== event.machine ||
    event.action !== 'guest' ||
    !device ||
    !/^dv_[A-Za-z0-9]{6,64}$/.test(device) ||
    !text?.trim() ||
    controlCommand(text)?.kind === 'server-browser' ||
    text.length > 2000 ||
    /^[\s\p{Cf}]*[!/]/u.test(text) ||
    !origin ||
    !origin.startsWith('https://') ||
    !isOrigin(origin) ||
    !hasFeature(machine, 'desktop-origin') ||
    connectionStore.get(machine)?.k !== 'live' ||
    pending.has(chat)
  )
    return false;
  pending.add(chat);
  try {
    const clientId = uuidv7();
    const res = await runCommand(
      machine,
      'send',
      {
        conversationId: chat,
        clientId,
        kind: 'prompt',
        mode: 'queue',
        attachmentIds: [],
        desktop: { device },
        text:
          'Используй только чистый браузер этого устройства и текущего чата на ' +
          origin +
          '. Если он недоступен, остановись. Не переноси задачу в другой браузер или приложение.\n' +
          text,
      },
      clientId,
    ).done;
    return res.k === 'done';
  } finally {
    pending.delete(chat);
  }
}
