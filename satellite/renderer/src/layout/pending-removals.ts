// Artifact chips the user removed, until the daemon's list agrees.
//
// A removal is applied on screen at once, ahead of the daemon. The list
// the app polls can still hold the artifact for a moment: a poll sent
// before the removal can answer after it. So a removed artifact stays
// hidden until the daemon has confirmed the removal AND a list arrives
// without it. A removal the daemon refused is cancelled, and the chip
// comes back from the daemon's own list.

import type { PaneArtifact } from "@proto/proto";

export class PendingRemovals {
  /** url -> whether the daemon has confirmed the removal. */
  private readonly pending = new Map<string, boolean>();

  get size(): number {
    return this.pending.size;
  }

  /** The user removed `url`; the daemon has not answered yet. */
  add(url: string): void {
    this.pending.set(url, false);
  }

  /** The daemon removed `url`. */
  confirm(url: string): void {
    if (this.pending.has(url)) this.pending.set(url, true);
  }

  /** The daemon refused: `url` is shown again. */
  cancel(url: string): void {
    this.pending.delete(url);
  }

  /** `list` without the artifacts being removed. */
  filter(list: readonly PaneArtifact[]): readonly PaneArtifact[] {
    if (this.pending.size === 0) return list;
    return list.filter((a) => !this.pending.has(a.url));
  }

  /**
   * A fresh list from the daemon: a confirmed removal it no longer holds
   * is done, and forgotten.
   */
  settle(list: readonly PaneArtifact[]): void {
    const listed = new Set(list.map((a) => a.url));
    for (const [url, confirmed] of this.pending) {
      if (confirmed && !listed.has(url)) this.pending.delete(url);
    }
  }
}
