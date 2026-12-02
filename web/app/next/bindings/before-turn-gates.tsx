import type { ReactNode } from 'react';
import type { ConvId } from '@/next/protocol/v2';
import { openGates, useGates } from '@/next/stores/conversation';

/** A launch may ask for input before there is a turn to hold its card. */
const BeforeTurnGates = ({ conv, renderGate }: { conv: ConvId; renderGate: (id: string) => ReactNode }) => {
  const { permissions } = openGates(useGates(conv));
  return permissions.filter((p) => p.turnId === null).map((p) => renderGate(p.id));
};

export default BeforeTurnGates;
