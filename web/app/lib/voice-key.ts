/**
 * The dictation key: one key of the person's choice, a single tap of which starts dictation and the next
 * ends it. No holding and no chord, so a lone modifier with its side (the right Option) can be the key. Pure: no
 * browser or React here.
 */

const MODIFIER = /^(Alt|Control|Shift|Meta)(Left|Right)$/;
const FUNCTION = /^F([1-9]|1[0-9]|2[0-4])$/;
const OTHER: readonly string[] = ['Pause', 'ScrollLock', 'Insert', 'ContextMenu'];

/**
 * `KeyboardEvent.code` of a key that may be the dictation key: modifiers with their side, function keys and a few keys
 * that type nothing. A key that types or edits text is refused, or the composer could not be typed in.
 */
export const isAssignableVoiceKey = (code: unknown): code is string =>
  typeof code === 'string' && (MODIFIER.test(code) || FUNCTION.test(code) || OTHER.includes(code));
