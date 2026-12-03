// What the tab bar needs to know about pane hibernation.
//
// The daemon stops the process of a Claude pane that has sat idle (and
// restores panes asleep after a restart); such a pane reports
// `state: "hibernated"`. The user can also opt a pane out with
// `keep_awake`. Neither travels over the pane WebSocket, so the renderer
// learns them from the periodic `GET /projects/:id` it already makes for
// tab titles and keeps the latest answer here.

import type { Pane } from "@proto/proto";
import type { HostRef } from "../host";

export interface PaneSleepInfo {
  /** The pane has no process right now; typing into it resumes it. */
  hibernated: boolean;
  /** The user opted this pane out of idle hibernation. */
  keepAwake: boolean;
  /**
   * Whether the chat reports to the orchestrator when a turn ends.
   * Undefined when the daemon did not say.
   */
  reportBack?: boolean;
}

interface Entry extends PaneSleepInfo {
  host: HostRef;
}

export class PaneSleepStore {
  private readonly byPane = new Map<string, Entry>();

  get(paneId: string): PaneSleepInfo | undefined {
    const e = this.byPane.get(paneId);
    return e
      ? { hibernated: e.hibernated, keepAwake: e.keepAwake, reportBack: e.reportBack }
      : undefined;
  }

  /**
   * Replace what is known about `host`'s panes with `panes`. Panes of
   * that host missing from the list are forgotten; other hosts' panes
   * are untouched. Returns true when anything a tab shows has changed,
   * so the caller can skip a repaint otherwise.
   */
  update(host: HostRef, panes: Pane[]): boolean {
    let changed = false;
    const seen = new Set<string>();
    for (const p of panes) {
      seen.add(p.id);
      const next: Entry = {
        host,
        hibernated: p.state === "hibernated",
        keepAwake: p.keep_awake === true,
        reportBack: p.report_back,
      };
      const prev = this.byPane.get(p.id);
      if (
        !prev ||
        prev.host !== host ||
        prev.hibernated !== next.hibernated ||
        prev.keepAwake !== next.keepAwake ||
        prev.reportBack !== next.reportBack
      ) {
        changed = true;
      }
      this.byPane.set(p.id, next);
    }
    for (const [id, e] of this.byPane) {
      if (e.host === host && !seen.has(id)) {
        this.byPane.delete(id);
        changed = true;
      }
    }
    return changed;
  }

  /** Apply a local change ahead of the daemon confirming it. */
  setKeepAwake(paneId: string, keepAwake: boolean): void {
    const e = this.byPane.get(paneId);
    if (e) this.byPane.set(paneId, { ...e, keepAwake });
  }

  /** Apply a local change ahead of the daemon confirming it. */
  setReportBack(paneId: string, reportBack: boolean): void {
    const e = this.byPane.get(paneId);
    if (e) this.byPane.set(paneId, { ...e, reportBack });
  }
}
