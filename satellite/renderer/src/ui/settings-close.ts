// Leaving the Settings view without saving: a Back button, Esc and ⌘,.
//
// Settings is drawn over the whole app while the workspace keeps running
// behind it, so the app's own shortcuts (⌘W closes a pane, ⌘T opens one…)
// are held back while it is open. Unsaved changes in the main form are
// confirmed before they are dropped; the daemon-side sections save on
// their own.

export interface SettingsCloseOptions {
  /** Leave Settings (the app reloads into the workspace). */
  onClose: () => void;
  /** Ask whether unsaved changes may be dropped. */
  confirmDiscard: () => Promise<boolean>;
  isDirty: () => boolean;
}

/** Keys with a modifier that keep their editing meaning in form fields. */
const EDITING_KEYS = new Set(["c", "v", "x", "a", "z", "y"]);

/** An Esc forwarded by the main process within this long of one the page saw is the same key. */
const SAME_KEY_MS = 500;

interface ActiveSettings {
  requestClose: () => void;
  /** When the page itself last saw Esc. */
  lastDomEscape: () => number;
  /** True while a dialog opened over Settings should get Esc itself. */
  dialogOpen: () => boolean;
}

let active: ActiveSettings | null = null;

/**
 * Close the open Settings view, if there is one. Returns false when none
 * is open, so the caller can open it instead (the menu's ⌘,). With
 * "escape" (the Esc the main process forwards) a dialog open over
 * Settings keeps it.
 */
export function closeOpenSettings(reason: "menu" | "escape" = "menu"): boolean {
  if (!active) return false;
  if (reason === "escape" && (active.dialogOpen() || performance.now() - active.lastDomEscape() < SAME_KEY_MS)) {
    return true;
  }
  active.requestClose();
  return true;
}

/**
 * Wire closing into a rendered Settings view: a Back button in
 * `.settings-back-slot`, and the keys. Returns a function that removes it.
 */
export function installSettingsClose(root: HTMLElement, opts: SettingsCloseOptions): () => void {
  let closing = false;
  let lastDomEscape = -Infinity;
  // A dialog already in the page is not one opened over Settings: a stale
  // or hidden overlay must not keep Esc from working.
  const before = new Set(document.querySelectorAll(".new-pane-dialog"));
  const dialogOpen = (): boolean =>
    Array.from(document.querySelectorAll<HTMLElement>(".new-pane-dialog")).some(
      (el) => !before.has(el) && !el.hidden && getComputedStyle(el).display !== "none",
    );
  const requestClose = (): void => {
    if (closing) return;
    closing = true;
    void (async () => {
      try {
        if (opts.isDirty() && !(await opts.confirmDiscard())) return;
        dispose();
        opts.onClose();
      } finally {
        closing = false;
      }
    })();
  };

  const slot = root.querySelector(".settings-back-slot");
  const back = document.createElement("button");
  back.id = "s-back";
  back.type = "button";
  back.className = "secondary settings-back";
  back.textContent = "← Back";
  back.title = "Back without saving (Esc)";
  back.addEventListener("click", requestClose);
  slot?.appendChild(back);

  const onKey = (e: KeyboardEvent): void => {
    const mod = e.metaKey || e.ctrlKey;
    if (!mod && e.key === "Escape") {
      lastDomEscape = performance.now();
      // A dialog on top handles its own Esc.
      if (dialogOpen()) return;
      e.preventDefault();
      e.stopImmediatePropagation();
      requestClose();
      return;
    }
    if (!mod) return;
    const lower = e.key.toLowerCase();
    if (lower === "," || lower === "w") {
      e.preventDefault();
      e.stopImmediatePropagation();
      requestClose();
      return;
    }
    // Keep every other app shortcut from acting on the panes behind;
    // editing keys keep their default in the fields.
    if (!EDITING_KEYS.has(lower)) e.preventDefault();
    e.stopImmediatePropagation();
  };
  // Capture on window runs before the app's window-level shortcuts.
  window.addEventListener("keydown", onKey, true);

  function dispose(): void {
    window.removeEventListener("keydown", onKey, true);
    if (active === self) active = null;
  }
  const self: ActiveSettings = { requestClose, dialogOpen, lastDomEscape: () => lastDomEscape };
  active = self;
  return dispose;
}

/**
 * A fingerprint of every field's value under `root`, skipping the parts
 * matched by `exclude`, for telling whether the form was edited.
 */
export function formSnapshot(root: HTMLElement, exclude: string[] = []): string {
  const skip = exclude.map((sel) => Array.from(root.querySelectorAll(sel)));
  const fields = Array.from(root.querySelectorAll<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>("input, select, textarea"));
  return JSON.stringify(
    fields
      .filter((f) => !skip.some((els) => els.some((el) => el.contains(f))))
      .map((f) => (f instanceof HTMLInputElement && (f.type === "checkbox" || f.type === "radio") ? f.checked : f.value)),
  );
}
