// Shares out WebGL renderers between terminal panes.
//
// Chromium allows 16 live WebGL contexts per renderer process. Past that
// it drops the OLDEST one, which leaves that terminal blank until xterm
// gives up on it and falls back to the DOM renderer for good (issue
// #252). A pane only needs WebGL while it is on screen, so panes ask this
// budget for a slot when shown and give it back when hidden or closed.
// When every slot is taken, the pane shown longest ago gives its slot up
// and draws with the DOM renderer until a slot frees.

/**
 * Most panes holding a WebGL renderer at once, per window. Well under
 * Chromium's 16 so other canvases in the window keep some headroom; a
 * split view rarely shows more than a handful of panes.
 */
export const DEFAULT_MAX_WEBGL_PANES = 10;

/** What the budget asks of a pane. Both are called synchronously. */
export interface WebglBudgetHolder {
  /** The slot was taken back for another pane: drop the WebGL renderer now. */
  onWebglEvicted(): void;
  /** A slot freed while this pane was waiting for one: call `tryAcquire` to take it. */
  onWebglSlotFree(): void;
}

export class WebglBudget {
  // Least recently shown first.
  private readonly holders: WebglBudgetHolder[] = [];
  // Shown panes without a slot, oldest request first.
  private readonly waiting: WebglBudgetHolder[] = [];

  constructor(private readonly max: number = DEFAULT_MAX_WEBGL_PANES) {
    if (!Number.isInteger(max) || max < 1) {
      throw new Error(`WebglBudget: max must be a positive integer, got ${max}`);
    }
  }

  /**
   * Give `h` a slot, or mark the one it holds as most recently shown.
   * When the budget is full the least recently shown holder is evicted;
   * it is still on screen, so it waits for the next free slot.
   *
   * Only for a pane that really just became visible: calling this on
   * every layout refresh would let shown panes evict each other in turn.
   */
  acquire(h: WebglBudgetHolder): void {
    remove(this.waiting, h);
    if (remove(this.holders, h)) {
      this.holders.push(h);
      return;
    }
    while (this.holders.length >= this.max) {
      const evicted = this.holders.shift()!;
      this.waiting.push(evicted);
      evicted.onWebglEvicted();
    }
    this.holders.push(h);
  }

  /**
   * Take a free slot for `h` without evicting anyone. True when `h` holds
   * a slot afterwards (an already-held slot keeps its LRU position).
   */
  tryAcquire(h: WebglBudgetHolder): boolean {
    if (this.holders.includes(h)) return true;
    if (this.holders.length >= this.max) return false;
    remove(this.waiting, h);
    this.holders.push(h);
    return true;
  }

  /**
   * Take back the slot `h` holds and stop it waiting. A freed slot goes
   * to the pane that has waited longest — never back to `h` itself.
   */
  release(h: WebglBudgetHolder): void {
    remove(this.waiting, h);
    if (!remove(this.holders, h)) return;
    this.grantFreeSlots();
  }

  /** Queue `h` (shown, without a slot) for the next free slot. */
  wait(h: WebglBudgetHolder): void {
    if (this.holders.includes(h) || this.waiting.includes(h)) return;
    this.waiting.push(h);
  }

  // Read-only accessors for tests and devtools debugging.

  holds(h: WebglBudgetHolder): boolean {
    return this.holders.includes(h);
  }

  isWaiting(h: WebglBudgetHolder): boolean {
    return this.waiting.includes(h);
  }

  holderCount(): number {
    return this.holders.length;
  }

  private grantFreeSlots(): void {
    while (this.holders.length < this.max && this.waiting.length > 0) {
      const next = this.waiting.shift()!;
      next.onWebglSlotFree();
      // A holder that declined (or could not load WebGL) must not be
      // offered the slot again in this loop.
      if (!this.holders.includes(next)) remove(this.waiting, next);
    }
  }
}

function remove<T>(list: T[], item: T): boolean {
  const i = list.indexOf(item);
  if (i < 0) return false;
  list.splice(i, 1);
  return true;
}

/** The budget every pane in this window shares unless given its own. */
export const sharedWebglBudget = new WebglBudget();
