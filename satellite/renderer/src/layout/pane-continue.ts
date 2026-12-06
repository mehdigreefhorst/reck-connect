// Which panes offer a Continue (a resumed chat cut off mid-turn, phase 7).
// Like hibernation, `continue_offered` does not travel over the pane
// WebSocket: the renderer reads it from the periodic `GET /projects/:id`
// and keeps the latest answer here, per host.
//
// A local answer (the user clicked, dismissed or typed) hides the offer at
// once and keeps it hidden until a poll says the daemon dropped it too, so
// a poll that left before the click does not bring it back.

import type { Pane } from "@proto/proto";
import type { HostRef } from "../host";

interface Entry {
  host: HostRef;
  offered: boolean;
}

export class PaneContinueStore {
  private readonly byPane = new Map<string, Entry>();
  private readonly answered = new Set<string>();

  offered(paneId: string): boolean {
    return !this.answered.has(paneId) && this.byPane.get(paneId)?.offered === true;
  }

  /**
   * Replace what is known about `host`'s panes. Returns true when what
   * offered() reports changed for any pane.
   */
  update(host: HostRef, panes: readonly Pane[]): boolean {
    let changed = false;
    const seen = new Set<string>();
    for (const p of panes) {
      seen.add(p.id);
      const before = this.offered(p.id);
      const offered = p.continue_offered === true;
      // The daemon agrees the offer is gone: the local answer is settled.
      if (!offered) this.answered.delete(p.id);
      this.byPane.set(p.id, { host, offered });
      if (this.offered(p.id) !== before) changed = true;
    }
    for (const [id, e] of this.byPane) {
      if (e.host === host && !seen.has(id)) {
        if (this.offered(id)) changed = true;
        this.byPane.delete(id);
        this.answered.delete(id);
      }
    }
    return changed;
  }

  /** The user answered the offer here; hide it ahead of the daemon. */
  answer(paneId: string): void {
    this.answered.add(paneId);
  }

  /**
   * The answer failed. The daemon puts the offer back only when nothing
   * reached the chat, so the next poll decides whether it shows again.
   */
  unanswer(paneId: string): void {
    this.answered.delete(paneId);
    const e = this.byPane.get(paneId);
    if (e) this.byPane.set(paneId, { ...e, offered: false });
  }
}
