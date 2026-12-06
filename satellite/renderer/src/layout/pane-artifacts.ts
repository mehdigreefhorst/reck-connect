// The Claude artifacts each chat published, for the chip strip at the
// bottom of its pane (ui/artifact-strip.ts).
//
// Like hibernation state they do not travel over the pane WebSocket: the
// renderer learns them from the periodic `GET /projects/:id` and keeps the
// latest answer here.

import type { Pane, PaneArtifact } from "@proto/proto";
import type { HostRef } from "../host";
import { PendingRemovals } from "./pending-removals";

interface Entry {
  host: HostRef;
  /** The daemon's list, as last polled. */
  artifacts: readonly PaneArtifact[];
}

const NONE: readonly PaneArtifact[] = Object.freeze([]);

export class PaneArtifactStore {
  private readonly byPane = new Map<string, Entry>();
  /** Chips the user removed that the daemon's list may still hold. */
  private readonly removals = new Map<string, PendingRemovals>();

  /** The pane's artifacts to show, newest first. Empty when it has none. */
  get(paneId: string): readonly PaneArtifact[] {
    const listed = this.byPane.get(paneId)?.artifacts ?? NONE;
    return this.removals.get(paneId)?.filter(listed) ?? listed;
  }

  /**
   * Replace what is known about `host`'s panes with `panes`. Panes of
   * that host missing from the list are forgotten; other hosts' panes are
   * untouched. Returns true when any strip has changed.
   */
  update(host: HostRef, panes: readonly Pane[]): boolean {
    // What each of this host's panes shows now, to compare with afterwards.
    const ids = new Set(panes.map((p) => p.id));
    for (const [id, e] of this.byPane) if (e.host === host) ids.add(id);
    const before = new Map(Array.from(ids, (id) => [id, this.get(id)] as const));

    const listed = new Set<string>();
    for (const p of panes) {
      const artifacts = p.artifacts ?? NONE;
      this.settleRemovals(p.id, artifacts);
      if (artifacts.length === 0) continue;
      listed.add(p.id);
      this.byPane.set(p.id, { host, artifacts });
    }
    for (const [id, e] of this.byPane) {
      if (e.host === host && !listed.has(id)) this.byPane.delete(id);
    }
    // A pane that is gone takes its pending removals with it.
    for (const id of this.removals.keys()) {
      if (before.has(id) && !ids.has(id)) this.removals.delete(id);
    }
    return Array.from(ids).some((id) => !sameArtifacts(before.get(id) ?? NONE, this.get(id)));
  }

  /** Hide one artifact at once, ahead of the daemon removing it. */
  remove(paneId: string, url: string): void {
    const pending = this.removals.get(paneId) ?? new PendingRemovals();
    pending.add(url);
    this.removals.set(paneId, pending);
  }

  /** The daemon removed it: it stays hidden until its list agrees. */
  confirmRemoval(paneId: string, url: string): void {
    this.removals.get(paneId)?.confirm(url);
  }

  /** The daemon refused: the artifact shows again, from the daemon's list. */
  cancelRemoval(paneId: string, url: string): void {
    const pending = this.removals.get(paneId);
    if (!pending) return;
    pending.cancel(url);
    if (pending.size === 0) this.removals.delete(paneId);
  }

  private settleRemovals(paneId: string, listed: readonly PaneArtifact[]): void {
    const pending = this.removals.get(paneId);
    if (!pending) return;
    pending.settle(listed);
    if (pending.size === 0) this.removals.delete(paneId);
  }
}

/** Same artifacts, in the same order, with the same titles. */
export function sameArtifacts(a: readonly PaneArtifact[], b: readonly PaneArtifact[]): boolean {
  if (a.length !== b.length) return false;
  return a.every((x, i) => x.url === b[i].url && x.title === b[i].title);
}
