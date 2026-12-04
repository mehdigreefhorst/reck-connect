// Keeps "a sleeping pane shows its conversation" true.
//
// A hibernated Claude pane has no process, so its terminal has nothing to
// show. Instead of a dead screen, the pane shows the conversation rebuilt
// from the transcript (the History overlay in its sleeping mode), which the
// user can scroll and read before deciding to continue the chat. This runs
// after every pane-state poll and opens or removes those overlays to match.

export interface SleepOverlayController {
  openSleeping(paneId: string, onWake: () => void): Promise<void>;
  closeSleeping(paneId: string): void;
  isSleeping(paneId: string): boolean;
  /** Show (or, with null, hide) why a sleeping pane is asleep. */
  setSleepReason(paneId: string, text: string | null): void;
}

export interface SleepOverlaySyncDeps {
  /** Every pane in the current layout. */
  panes: readonly { paneId: string; kind: string }[];
  isHibernated(paneId: string): boolean;
  /** The plain line saying why the pane is asleep, or null. */
  sleepReason?(paneId: string): string | null;
  controller: SleepOverlayController;
  /** The user clicked the transcript or typed into the sleeping pane. */
  onWake(paneId: string): void;
}

export function syncSleepOverlays(deps: SleepOverlaySyncDeps): void {
  for (const { paneId, kind } of deps.panes) {
    if (kind !== "claude") continue;
    const asleep = deps.isHibernated(paneId);
    const showing = deps.controller.isSleeping(paneId);
    if (asleep && !showing) {
      void deps.controller.openSleeping(paneId, () => deps.onWake(paneId));
    } else if (!asleep && showing) {
      deps.controller.closeSleeping(paneId);
    }
    // The record can land a poll after the pane is seen asleep, so the
    // line is refreshed on every pass.
    if (asleep && deps.controller.isSleeping(paneId)) {
      deps.controller.setSleepReason(paneId, deps.sleepReason?.(paneId) ?? null);
    }
  }
}
