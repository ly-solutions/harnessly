// Only a mounted editor can offer a board. Never accept a file name or selection from speech.
import type { ConvId, MachineId } from '@/next/protocol/v2';

interface BoardTarget {
  design: string;
  machine: MachineId;
  chat: ConvId | null;
  file: string;
  selection: () => string;
}
const boards = new Set<BoardTarget>();
export function offerControlBoard(board: BoardTarget) {
  boards.add(board);
  return () => {
    boards.delete(board);
  };
}
export function controlBoard(design: string, machine?: string) {
  const match = [...boards].filter((b) => b.design === design && (!machine || machine === b.machine));
  return match.length === 1 ? match[0] : undefined;
}
