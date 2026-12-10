// A chat live in several windows (#332): this window's terminals ask main
// which of them sets a chat's size, and show a label while another does.

import type { TerminalRole, TerminalSizeShare } from "@client-core/terminal/terminal-pane";

export interface TermRoleMessage {
  /** The window this terminal follows, by name; null when it follows none. */
  follows: string | null;
  size: { cols: number; rows: number } | null;
  answers: boolean;
}

/** `reckAPI.windows.term`; see preload.ts. */
export interface TermSizeBridge {
  attach(id: number, chat: string, visible: boolean): TermRoleMessage;
  detach(id: number): void;
  visible(id: number, visible: boolean): void;
  click(id: number): void;
  report(id: number, cols: number, rows: number): void;
  onRole(cb: (id: number, role: TermRoleMessage) => void): void;
}

/** A press that moved further than this was a drag, not a click. */
const CLICK_SLOP_PX = 4;

const ALONE: TermRoleMessage = { follows: null, size: null, answers: true };

export type MakeTerminalShare = (chat: string) => TerminalSizeShare;

/** Null without a bridge: every terminal then sets its own size. */
export function createTerminalShare(bridge: TermSizeBridge | undefined): MakeTerminalShare | null {
  if (!bridge) return null;
  let nextId = 1;
  const live = new Map<number, Share>();
  bridge.onRole((id, role) => live.get(id)?.receive(role));
  return (chat) => {
    const id = nextId++;
    const share = new Share(bridge, id, chat, () => live.delete(id));
    live.set(id, share);
    return share;
  };
}

class Share implements TerminalSizeShare {
  private now: TermRoleMessage = ALONE;
  private cb: () => void = () => {};
  private visible = true;
  private container: HTMLElement | null = null;
  private label: HTMLElement | null = null;

  constructor(
    private readonly bridge: TermSizeBridge,
    private readonly id: number,
    private readonly chat: string,
    private readonly forget: () => void,
  ) {}

  role(): TerminalRole {
    return { follows: this.now.follows !== null, size: this.now.size, answers: this.now.answers };
  }

  onRole(cb: () => void): void {
    this.cb = cb;
  }

  receive(role: TermRoleMessage): void {
    this.now = role;
    this.syncLabel();
    this.cb();
  }

  sized(cols: number, rows: number): void {
    this.bridge.report(this.id, cols, rows);
  }

  shown(visible: boolean): void {
    this.visible = visible;
    if (this.container) this.bridge.visible(this.id, visible);
  }

  mounted(container: HTMLElement, hasSelection: () => boolean): void {
    this.container = container;
    this.now = this.bridge.attach(this.id, this.chat, this.visible);
    this.syncLabel();
    this.watchClicks(container, hasSelection);
  }

  dispose(): void {
    this.forget();
    if (this.container) this.bridge.detach(this.id);
  }

  /** Only a plain click: a reflow halfway would lose the text being selected. */
  private watchClicks(container: HTMLElement, hasSelection: () => boolean): void {
    let down: { x: number; y: number } | null = null;
    container.addEventListener(
      "mousedown",
      (e) => {
        down = e.button === 0 ? { x: e.clientX, y: e.clientY } : null;
      },
      true,
    );
    container.addEventListener(
      "mouseup",
      (e) => {
        const from = down;
        down = null;
        if (!from || e.button !== 0 || hasSelection()) return;
        if (Math.hypot(e.clientX - from.x, e.clientY - from.y) > CLICK_SLOP_PX) return;
        this.bridge.click(this.id);
      },
      true,
    );
  }

  private syncLabel(): void {
    const by = this.now.follows;
    if (by === null || !this.container) {
      this.label?.remove();
      this.label = null;
      return;
    }
    if (!this.label) {
      const label = document.createElement("button");
      label.type = "button";
      label.className = "pane-size-label";
      label.addEventListener("click", () => this.bridge.click(this.id));
      this.container.appendChild(label);
      this.label = label;
    }
    this.label.textContent = `Sized for ${by}. Click to fit this window`;
  }
}
