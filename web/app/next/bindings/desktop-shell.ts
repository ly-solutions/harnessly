// The desktop shell's own surfaces outside the window: the menu-bar (tray) icon shows what the person's
// chats are doing and lists them, a chat picked there opens here, and the quick prompt's global hotkey puts the person
// on a new chat's prompt. A browser has none of it: every hook here does nothing without the shell.
import { useEffect, useRef } from 'react';
import { nativeShell } from '@/next/lib/native/native';
import type { NativeMethods } from '@/next/lib/native/schema.gen';
import { locale } from '@/next/i18n';
import { useThemeMaybe } from '@/platform/theme';
import { CHAT_STATUS, type ISidebarChat, type TChatStatus } from '@/next/features/sidebar/types';

export type TTrayStatus = NativeMethods['tray.status']['params'];
type TTrayState = TTrayStatus['chats'][number]['state'];

/** The chats the menu lists at most (the shell keeps to the same). */
export const TRAY_CHATS = 8;

const WORKING: ReadonlySet<TChatStatus> = new Set([
  CHAT_STATUS.thinking,
  CHAT_STATUS.background,
  CHAT_STATUS.delegated,
]);
const WAITING: ReadonlySet<TChatStatus> = new Set([CHAT_STATUS.question, CHAT_STATUS.perm, CHAT_STATUS.plan]);

const trayState = (status: TChatStatus): TTrayState => {
  if (WAITING.has(status)) return 'waiting';
  if (WORKING.has(status)) return 'working';
  if (status === CHAT_STATUS.done) return 'done';
  if (status === CHAT_STATUS.failed) return 'failed';
  return 'idle';
};

/** First the chats waiting for the person, then the ones at work, then the ones just done or failed. */
const RANK: Record<TTrayState, number> = { waiting: 0, working: 1, done: 2, failed: 2, idle: 3 };

/** What the tray shows for the person's chats: the counts and the chats worth a click, newest first in each group. */
export const trayStatusOf = (chats: readonly ISidebarChat[]): TTrayStatus => {
  let working = 0;
  let waiting = 0;
  const listed: { chat: ISidebarChat; state: TTrayState }[] = [];
  for (const chat of chats) {
    const state = trayState(chat.status);
    if (state === 'working') working++;
    if (state === 'waiting') waiting++;
    if (state !== 'idle') listed.push({ chat, state });
  }
  listed.sort((a, b) => RANK[a.state] - RANK[b.state] || b.chat.lastActivityAt - a.chat.lastActivityAt);
  return {
    working,
    waiting,
    chats: listed.slice(0, TRAY_CHATS).map(({ chat, state }) => ({ id: chat.id, title: chat.title, state })),
  };
};

export interface IDesktopShellOptions {
  /** The person's chats as the sidebar shows them; null while they load. */
  chats: readonly ISidebarChat[] | null;
  openChat: (id: string) => void;
  /** A new chat's prompt, in front. */
  newChat: () => void;
}

export const useDesktopShell = ({ chats, openChat, newChat }: IDesktopShellOptions): void => {
  const actions = useRef({ openChat, newChat });
  useEffect(() => {
    actions.current = { openChat, newChat };
  });

  useEffect(() => {
    const stops: (() => void)[] = [];
    let gone = false;
    void nativeShell().then((native) => {
      if (gone || !native) return;
      if (native.has('chat.open'))
        stops.push(
          native.on('chat.open', (p) => {
            if (p?.chat) actions.current.openChat(p.chat);
          }),
        );
      if (native.has('quick.prompt')) stops.push(native.on('quick.prompt', () => actions.current.newChat()));
    });
    return () => {
      gone = true;
      stops.forEach((stop) => stop());
    };
  }, []);

  // The shell draws its tray menu and the window's background before the page is there: it keeps both for that.
  const language = locale();
  useEffect(() => {
    void nativeShell().then((native) => {
      if (native?.has('app.locale'))
        void native.call('app.locale', { locale: language }).catch(() => undefined);
    });
  }, [language]);
  const worn = useThemeMaybe();
  // A look of the person's may ask for its own light or dark; else what they chose, «as the system» included.
  const theme = worn && (worn.resolvedTheme === worn.naturalTheme ? worn.theme : worn.resolvedTheme);
  useEffect(() => {
    if (!theme) return;
    void nativeShell().then((native) => {
      if (native?.has('app.theme')) void native.call('app.theme', { theme }).catch(() => undefined);
    });
  }, [theme]);

  /** The last status sent: the list changes on every streamed word, the tray only when what it shows does. */
  const sent = useRef('');
  useEffect(() => {
    if (!chats) return;
    const status = trayStatusOf(chats);
    const key = JSON.stringify(status);
    if (key === sent.current) return;
    sent.current = key;
    void nativeShell().then((native) => {
      if (native?.has('tray.status')) void native.call('tray.status', status).catch(() => undefined);
    });
  }, [chats]);
};
