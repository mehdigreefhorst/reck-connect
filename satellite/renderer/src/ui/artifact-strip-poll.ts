// The artifact strip for a window that shows one pane on its own (the
// popout). The main window learns each pane's artifacts from the project
// poll it already runs; a popout has no such poll, so this keeps one
// pane's strip current with a small one of its own.

import type { PaneArtifact } from "@proto/proto";
import { PendingRemovals } from "../layout/pending-removals";
import { syncArtifactStrip } from "./artifact-strip";

/** How long after one read of a lone pane's artifacts the next starts. */
export const ARTIFACT_POLL_MS = 2000;

export interface ArtifactStripPollOptions {
  /** The pane's positioned box, where the strip mounts. */
  anchor: HTMLElement;
  /** Read the pane's artifacts, newest first. */
  fetchArtifacts(): Promise<readonly PaneArtifact[]>;
  /** Take one artifact off the pane's strip on the daemon. */
  removeArtifact(artifact: PaneArtifact): Promise<unknown>;
  /** A removal the daemon refused. */
  onRemoveFailed?(err: unknown): void;
  intervalMs?: number;
}

/** Start keeping the strip current. Returns a function that stops it. */
export function startArtifactStripPoll(opts: ArtifactStripPollOptions): () => void {
  let stopped = false;
  let timer: number | undefined;
  // The daemon's list, as last read; what is shown is this minus `removals`.
  let listed: readonly PaneArtifact[] = [];
  const removals = new PendingRemovals();
  // One warning per run of failures, not one every poll while it is down.
  let failing = false;

  const paint = () => {
    if (!stopped) syncArtifactStrip(opts.anchor, removals.filter(listed), { onRemove });
  };

  const onRemove = (artifact: PaneArtifact) => {
    removals.add(artifact.url);
    paint();
    opts.removeArtifact(artifact).then(
      () => removals.confirm(artifact.url),
      (err) => {
        removals.cancel(artifact.url);
        paint();
        try {
          opts.onRemoveFailed?.(err);
        } catch (e) {
          console.error("[artifact-strip] onRemoveFailed threw:", e);
        }
      },
    );
  };

  // Each read starts only after the last one ended, so answers cannot
  // arrive out of order and an old list cannot paint over a newer one.
  const tick = async () => {
    try {
      const next = await opts.fetchArtifacts();
      if (stopped) return;
      failing = false;
      listed = next;
      removals.settle(listed);
      paint();
    } catch (err) {
      // The daemon may be restarting: keep what is shown, try again.
      if (!failing) console.warn("[artifact-strip] poll failed, retrying:", err);
      failing = true;
    } finally {
      if (!stopped) timer = window.setTimeout(() => void tick(), opts.intervalMs ?? ARTIFACT_POLL_MS);
    }
  };

  void tick();
  return () => {
    stopped = true;
    if (timer !== undefined) window.clearTimeout(timer);
  };
}
