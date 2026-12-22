// The deck's line to the board on screen: only messages from that frame's window count (the stage keeps a second frame
// for the crossfade, which is not listened to until it is the one on screen), read through ./bridge. Keys pressed while
// the board has the focus come over as `tk:key` and are the deck's keys (use-deck-keys.ts).
import { readPageGo, type IPageGo } from '@/next/features/designly/page-link';
import { useEffect, useEffectEvent, useRef, type RefObject } from 'react';
import {
  postDeck,
  readDeckMessage,
  type TDeckBoardMessage,
  type TDeckHostMessage,
} from '@/next/features/designly/deck/bridge';
import type { IImageAct } from '@/next/features/designly/image-gen/image-act';
import { frameFailure } from '@/next/features/designly/frame-retry';
import { readBridgeMessage } from '@/next/features/designly/page-bridge';

/** The keys the board hands to the deck, as `KeyboardEvent.key`. */
const BOARD_KEYS: Record<string, string> = {
  Escape: 'Escape',
  Enter: 'Enter',
  Backspace: 'Backspace',
  Home: 'Home',
  End: 'End',
  PageUp: 'PageUp',
  PageDown: 'PageDown',
  F5: 'F5',
  f: 'f',
  F: 'F',
  c: 'c',
  p: 'p',
  P: 'P',
  r: 'r',
  n: 'n',
  N: 'N',
  b: 'b',
  B: 'B',
  w: 'w',
  W: 'W',
  l: 'l',
  L: 'L',
  g: 'g',
  G: 'G',
  '?': '?',
  '/': '/',
  '.': '.',
  ',': ',',
  '0': '0',
  '1': '1',
  '2': '2',
  '3': '3',
  '4': '4',
  '5': '5',
  '6': '6',
  '7': '7',
  '8': '8',
  '9': '9',
  ArrowLeft: 'ArrowLeft',
  ArrowRight: 'ArrowRight',
  ArrowUp: 'ArrowUp',
  ArrowDown: 'ArrowDown',
  Space: ' ',
  ' ': ' ',
};

/** A `tk:key` of the board as a `KeyboardEvent.key`; null for anything else. */
export const readBoardKey = (data: unknown): string | null => {
  if (!data || typeof data !== 'object') return null;
  const m = data as Record<string, unknown>;
  if (m.type !== 'tk:key' || typeof m.key !== 'string') return null;
  return Object.hasOwn(BOARD_KEYS, m.key) ? BOARD_KEYS[m.key] : null;
};

export interface IDeckBridge {
  /** Sends to the board on screen; nothing while there is none. */
  post: (message: TDeckHostMessage) => void;
}

/**
 * `frame` is the board on screen and `src` its address (the origin a message goes to). `onMessage` gets the board's
 * deck messages, `onKey` its keys.
 */
export const useDeckBridge = (
  frame: RefObject<HTMLIFrameElement | null>,
  src: string | null,
  onMessage: (message: TDeckBoardMessage) => void,
  onKey: (key: string) => void,
  /** The board's buttons on its pictures: the board is up (`hello`), or a button was pressed. */
  onImage?: (message: 'hello' | IImageAct) => void,
  /** A link of the slide to another page of the deck (page-link.ts): the host turns to that slide. */
  onLink?: (go: IPageGo) => void,
  /** The slide's script asked the host to reload its frame (`tk:reload`, HRN-1395 / HRN-2220) or hub returned ServeReload. */
  onReload?: () => void,
  /** The slide's script finished initialising (`tk:lib-ready`): re-send deck mode so late loads never stay blank. */
  onLibReady?: () => void,
): IDeckBridge => {
  const link = useEffectEvent((go: IPageGo) => onLink?.(go));
  const reload = useEffectEvent(() => onReload?.());
  const libReady = useEffectEvent(() => onLibReady?.());
  const take = useEffectEvent(onMessage);
  const image = useEffectEvent((message: 'hello' | IImageAct) => onImage?.(message));
  const key = useEffectEvent(onKey);
  const srcRef = useRef(src);
  useEffect(() => {
    srcRef.current = src;
  }, [src]);
  useEffect(() => {
    const listen = (event: MessageEvent) => {
      const win = frame.current?.contentWindow;
      if (!win || event.source !== win) return;
      if (frameFailure(event.data) !== null) {
        reload();
        return;
      }
      const go = readPageGo(event.data);
      if (go) {
        link(go);
        return;
      }
      const read = readDeckMessage(event.data);
      if (read) {
        take(read);
        return;
      }
      const pressed = readBoardKey(event.data);
      if (pressed !== null) {
        key(pressed);
        return;
      }
      const said = readBridgeMessage(event.data);
      if (said?.k === 'lib-ready') libReady();
      if (said?.k === 'images-hello') image('hello');
      if (said?.k === 'image-act') image(said.act);
      if (said?.k === 'reload') reload();
    };
    window.addEventListener('message', listen);
    return () => window.removeEventListener('message', listen);
  }, [frame]);
  return {
    post: (message) => postDeck(frame.current, srcRef.current, message),
  };
};
