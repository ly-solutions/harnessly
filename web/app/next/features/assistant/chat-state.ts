// What an agent chat under the assistant's control is doing, in the words of the bar: the same reading of
// the agent's state as the voice router's, with a label each.
import type { Conversation } from '@/next/protocol/v2';

export const CHAT_STATE = {
  working: 'working',
  asks: 'asks',
  permission: 'permission',
  ready: 'ready',
  failed: 'failed',
  stopped: 'stopped',
} as const;
export type TChatState = (typeof CHAT_STATE)[keyof typeof CHAT_STATE];

export const chatStateOf = (c: Pick<Conversation, 'state' | 'lastTurn'> | undefined): TChatState => {
  if (!c) return CHAT_STATE.stopped;
  switch (c.state.k) {
    case 'working':
    case 'starting':
      return CHAT_STATE.working;
    case 'waiting-question':
      return CHAT_STATE.asks;
    case 'waiting-permission':
      return CHAT_STATE.permission;
    case 'launch-failed':
      return CHAT_STATE.failed;
    case 'stopped':
    case 'gone':
      return CHAT_STATE.stopped;
    default:
      return c.lastTurn?.status === 'failed' ? CHAT_STATE.failed : CHAT_STATE.ready;
  }
};
