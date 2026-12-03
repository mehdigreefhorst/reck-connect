// A per-surface top-right control stack. The search bar, the TTS control bar,
// and the History button all mount into ONE `.pane-controls` box so they stack
// vertically and snap to the top-right, never clipping. The visual order
// (search → TTS → history, history last) is enforced by CSS `order`, so it
// holds regardless of which control is created first or is currently present —
// whatever exists hugs the top-right, and History always sits at the bottom.
//
// The container is find-or-create + idempotent so the several owners that mount
// into it (SearchController, TtsController, PaneLayout for History) all resolve
// the same element without coordinating.

/** Find (or create) the `.pane-controls` stack that is a direct child of
 *  `anchor`. `anchor` is the positioned surface box — the pane wrapper, the
 *  popout body, the file-viewer root, or the transcript overlay root. */
export function ensurePaneControls(anchor: HTMLElement): HTMLElement {
  for (const child of Array.from(anchor.children)) {
    if (child.classList.contains("pane-controls")) return child as HTMLElement;
  }
  const stack = document.createElement("div");
  stack.className = "pane-controls";
  anchor.appendChild(stack);
  return stack;
}

interface ControlButtonSpec {
  /** Suffix of the button's own class: `pane-controls-<kind>`. */
  kind: string;
  icon: string;
  title: string;
  /** Initial `aria-pressed`; omit for a button that is not a toggle. */
  pressed?: boolean;
  onToggle(): void;
}

/** The one button every corner control is built from. Find-or-create by
 *  kind, so each `ensure…Button` is idempotent. Size, hover halo and the
 *  lit pressed state all come from `.pane-control-btn` in styles.css; a
 *  kind's own class only adds what is particular to it (stack order, the
 *  clock's spin, the mic's recording colours). */
function ensureControlButton(anchor: HTMLElement, spec: ControlButtonSpec): HTMLButtonElement {
  const stack = ensurePaneControls(anchor);
  const own = `pane-controls-${spec.kind}`;
  for (const child of Array.from(stack.children)) {
    if (child.classList.contains(own)) return child as HTMLButtonElement;
  }
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = `icon-btn pane-control-btn ${own}`;
  if (spec.pressed !== undefined) btn.setAttribute("aria-pressed", spec.pressed ? "true" : "false");
  btn.title = spec.title;
  btn.innerHTML = spec.icon;
  btn.addEventListener("click", (e) => {
    // Don't let the click reach the pane/tab beneath (focus/select handlers).
    e.stopPropagation();
    spec.onToggle();
  });
  stack.appendChild(btn);
  return btn;
}

export interface HistoryButtonOptions {
  /** Inner SVG markup for the clock icon. */
  icon: string;
  title?: string;
  onToggle(): void;
}

const HISTORY_TITLE_IDLE = "Chat history — scroll & search the full transcript";
const HISTORY_TITLE_OPEN = "Back to live terminal (Esc)";

/** Ensure a single History (clock) button lives in `anchor`'s control stack.
 *  Idempotent — repeated calls return the existing button. */
export function ensureHistoryButton(
  anchor: HTMLElement,
  opts: HistoryButtonOptions,
): HTMLButtonElement {
  // The clock doubles as the History-mode indicator: `aria-pressed` carries
  // the open/closed state (toggled via setHistoryButtonActive).
  const title = opts.title ?? HISTORY_TITLE_IDLE;
  const btn = ensureControlButton(anchor, {
    kind: "history", icon: opts.icon, title, pressed: false, onToggle: opts.onToggle,
  });
  btn.dataset.idleTitle ??= title;
  return btn;
}

export interface MicButtonOptions {
  /** Inner SVG markup for the mic icon. */
  icon: string;
  title?: string;
  onToggle(): void;
}

const MIC_TITLE = "Voice dictation — click or press the hotkey to talk";

/** Ensure a single dictation (mic) button lives in `anchor`'s control stack.
 *  Idempotent — repeated calls return the existing button. */
export function ensureMicButton(
  anchor: HTMLElement,
  opts: MicButtonOptions,
): HTMLButtonElement {
  const btn = ensureControlButton(anchor, {
    kind: "mic", icon: opts.icon, title: opts.title ?? MIC_TITLE, onToggle: opts.onToggle,
  });
  // `data-state` (idle | listening | transcribing) drives the CSS treatment
  // (e.g. a pulsing hue while recording); see setMicButtonState.
  btn.dataset.state ??= "idle";
  return btn;
}

/** Reflect the dictation state on `anchor`'s mic button (no-op if absent). */
export function setMicButtonState(
  anchor: HTMLElement,
  state: "idle" | "preparing" | "listening" | "transcribing",
): void {
  const btn = anchor.querySelector<HTMLButtonElement>(
    ":scope > .pane-controls > .pane-controls-mic",
  );
  if (!btn) return;
  btn.dataset.state = state;
  btn.setAttribute("aria-pressed", state === "listening" ? "true" : "false");
}

/** Reflect the History overlay's open state on `anchor`'s clock button.
 *  While open the clock holds the orange "lit" hue (CSS keys off
 *  `aria-pressed`) and the tooltip flips to the way back. No-op when the
 *  anchor has no History button (non-Claude panes, teardown races). The
 *  `:scope >` selector only matches `anchor`'s own stack, never one in a
 *  nested surface. Every control — search bar, TTS bar, History clock,
 *  in live AND History mode — mounts into this single stack, so the CSS
 *  `order` (search → TTS → history) always holds. */
export function setHistoryButtonActive(anchor: HTMLElement, active: boolean): void {
  const btn = anchor.querySelector<HTMLButtonElement>(
    ":scope > .pane-controls > .pane-controls-history",
  );
  if (!btn) return;
  btn.setAttribute("aria-pressed", active ? "true" : "false");
  btn.title = active ? HISTORY_TITLE_OPEN : btn.dataset.idleTitle ?? HISTORY_TITLE_IDLE;
}

export interface KeepAwakeButtonOptions {
  /** Inner SVG markup for the icon. */
  icon: string;
  onToggle(): void;
}

const KEEP_AWAKE_TITLE_OFF =
  "Keep awake — off. This pane goes to sleep after 75 minutes idle and resumes when you type";
const KEEP_AWAKE_TITLE_ON =
  "Keep awake — on. This pane stays running even when idle";

/** Ensure a single keep-awake toggle lives in `anchor`'s control stack.
 *  Idempotent — repeated calls return the existing button. The pressed
 *  state is set separately via setKeepAwakeButtonActive. */
export function ensureKeepAwakeButton(
  anchor: HTMLElement,
  opts: KeepAwakeButtonOptions,
): HTMLButtonElement {
  return ensureControlButton(anchor, {
    kind: "keep-awake", icon: opts.icon, title: KEEP_AWAKE_TITLE_OFF, pressed: false, onToggle: opts.onToggle,
  });
}

/** Reflect the keep-awake flag on `anchor`'s toggle (no-op if absent). */
export function setKeepAwakeButtonActive(anchor: HTMLElement, active: boolean): void {
  const btn = anchor.querySelector<HTMLButtonElement>(
    ":scope > .pane-controls > .pane-controls-keep-awake",
  );
  if (!btn) return;
  btn.setAttribute("aria-pressed", active ? "true" : "false");
  btn.title = active ? KEEP_AWAKE_TITLE_ON : KEEP_AWAKE_TITLE_OFF;
}

export interface ReportBackButtonOptions {
  /** Inner SVG markup for the icon. */
  icon: string;
  onToggle(): void;
}

const REPORT_BACK_TITLE_ON =
  "Report to orchestrator — on. The orchestrator hears when this chat finishes a turn, fails or needs you";
const REPORT_BACK_TITLE_OFF =
  "Report to orchestrator — off. This chat does not tell the orchestrator when it finishes";

/** Ensure a single report-back toggle lives in `anchor`'s control stack.
 *  Idempotent. The pressed state is set via setReportBackButtonActive. */
export function ensureReportBackButton(
  anchor: HTMLElement,
  opts: ReportBackButtonOptions,
): HTMLButtonElement {
  return ensureControlButton(anchor, {
    kind: "report-back", icon: opts.icon, title: REPORT_BACK_TITLE_ON, pressed: true, onToggle: opts.onToggle,
  });
}

/** Reflect the report-back flag on `anchor`'s toggle (no-op if absent). */
export function setReportBackButtonActive(anchor: HTMLElement, active: boolean): void {
  const btn = anchor.querySelector<HTMLButtonElement>(
    ":scope > .pane-controls > .pane-controls-report-back",
  );
  if (!btn) return;
  btn.setAttribute("aria-pressed", active ? "true" : "false");
  btn.title = active ? REPORT_BACK_TITLE_ON : REPORT_BACK_TITLE_OFF;
}
