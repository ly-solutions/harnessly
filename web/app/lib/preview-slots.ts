// Slot numbers of a person's preview hosts: dev servers and external sites never share a slot, so a popup of an
/** First and last slot of each target kind. */
export const SLOT_RANGES = Object.freeze({
  port: Object.freeze([1, 6] as const),
  url: Object.freeze([7, 8] as const),
});
