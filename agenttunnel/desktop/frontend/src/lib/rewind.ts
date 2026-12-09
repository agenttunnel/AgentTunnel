// Wire types and pure helpers for rewinding a thread to one of its turns. The
// daemon's checkpoint list (thread.checkpoints) is the only source of which
// turns have a snapshot, so a turn without an entry gets no rewind or changes.

import type { ImageRef } from "./rpc";

/** One turn's workspace snapshot, as thread.checkpoints lists it. */
export type Checkpoint = {
  id: string;
  turn: number;
  /** The turn's user message: the id a rewind and the transcript both use. */
  anchorMessageId: string;
};

/** The thread.rewind reply. `safetyRef` and `restoredFiles` appear only when
 * the rewind restored files. */
export type RewindResult = {
  ok: boolean;
  turn: number;
  checkpointId?: string;
  safetyRef?: string;
  prompt?: { text: string; images?: ImageRef[] };
  restoredFiles?: { restored: string[] | null; deleted: string[] | null; truncated: boolean };
};

/** Checkpoint id by the anchor message it belongs to. */
export function checkpointAnchors(list: Checkpoint[]): Map<string, string> {
  return new Map(list.map((c) => [c.anchorMessageId, c.id]));
}

/** The notice a finished rewind leaves on the thread. A rewind that restored
 * files names the safety ref, where the pre-rewind files are kept. */
export function rewindNotice(res: RewindResult): string {
  const turn = `Rewound to turn ${res.turn}.`;
  if (!res.safetyRef) return turn;
  const restored = res.restoredFiles;
  const count = (restored?.restored?.length ?? 0) + (restored?.deleted?.length ?? 0);
  const files = restored?.truncated
    ? "Files restored."
    : `${count} ${count === 1 ? "file" : "files"} restored.`;
  return `${turn} ${files} Files from before the rewind are kept at ${res.safetyRef}.`;
}
