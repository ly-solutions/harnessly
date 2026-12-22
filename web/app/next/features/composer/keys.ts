// The field's keys: Enter sends right away (into the agent's turn while it works, read at its next step), Alt/⌥+Enter
// sends after the turn (into the queue), Shift+Enter is a new line. Ctrl/Cmd+Enter sends right away too: a person who
// turned «Enter sends» off (Settings) has Enter as a new line everywhere, and that is what sends. On a touch keyboard
// Enter is a new line and the send button sends. An IME composition owns its Enter.

export const KEY_ACTION = { send: 'send', queue: 'queue', newline: 'newline' } as const;
export type TKeyAction = (typeof KEY_ACTION)[keyof typeof KEY_ACTION];

interface IKeyLike {
  key: string;
  shiftKey: boolean;
  ctrlKey: boolean;
  metaKey: boolean;
  altKey: boolean;
  isComposing: boolean;
}

/** A device whose only pointer is the finger, as the browser tells it. */
export const TOUCH_ONLY_QUERY = '(pointer: coarse) and (not (any-pointer: fine))';

/**
 * Whether a plain Enter is a new line, as on a phone or a tablet. Never on Windows: Chrome there may report the finger as
 * the only pointer of a laptop with a touch screen, keyboard and touchpad and all.
 */
export const enterIsNewline = (touchOnly: boolean, userAgent: string): boolean =>
  touchOnly && !/Windows NT/.test(userAgent);

/** What a key press in the field means; null: let the field have it. */
export const keyAction = (event: IKeyLike, touch: boolean, enterSends = true): TKeyAction | null => {
  if (event.key !== 'Enter' || event.isComposing) return null;
  if (event.altKey) return event.ctrlKey || event.metaKey || event.shiftKey ? null : KEY_ACTION.queue;
  if (event.ctrlKey || event.metaKey) return KEY_ACTION.send;
  if (event.shiftKey || touch || !enterSends) return KEY_ACTION.newline;
  return KEY_ACTION.send;
};

/** How text comes from a keyboard, as the browser names it: a key, an IME's composition, an autocorrection. A paste, a
 *  drop and the system's dictation are none of them. */
const TYPED: ReadonlySet<string> = new Set([
  'insertText',
  'insertCompositionText',
  'insertFromComposition',
  'insertReplacementText',
]);

/**
 * Whether a text put into the empty field is a press of the space and nothing else. It is told by the text, not by the
 * key: a screen keyboard of Android names no key (229, Unidentified). Some keyboards write a non-breaking space, and an
 * iPhone makes «. » of two.
 */
export const isTypedSpace = (text: string | null | undefined, inputType: string | undefined): boolean =>
  TYPED.has(inputType ?? '') && /^(?:[ \u00a0]{1,2}|\.[ \u00a0])$/.test(text ?? '');

/** ⌘⇧S (Ctrl+Shift+S): put the draft aside. */
export const isStashKey = (event: IKeyLike): boolean =>
  event.key.toLowerCase() === 's' &&
  event.shiftKey &&
  !event.altKey &&
  (event.ctrlKey || event.metaKey) &&
  !event.isComposing;

/** The shortcut as the person's keyboard writes it. */
export const stashHint = (): string =>
  typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘⇧S' : 'Ctrl+Shift+S';
