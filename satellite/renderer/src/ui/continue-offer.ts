// The Continue offer of a resumed chat (phase 7 of
// docs/plans/chats-survive-daemon-restart.md). A chat that was cut off
// mid-turn by a restart, a reboot or a crash is resumed with
// `continue_offered` set; this shows a banner on its pane with one button
// that sends the daemon's continue prompt. Nothing is sent until the user
// clicks (decision 5). Typing into the pane drops the offer: the daemon
// drops it on the first input, and the banner goes at once, here.
//
// Built on the shared action banner and the shared .btn styles.

import { mountActionBanner, type ActionBannerHandle } from "./action-banner";

/** The gist of the daemon's continue prompt, for the button's tooltip. */
export const CONTINUE_PROMPT_HINT = "Continue where you left off";

export interface ContinueOfferCallbacks {
  /** Continue was clicked: send the prompt. */
  onContinue: () => void;
  /** The offer was dismissed without sending anything. */
  onDismiss: () => void;
  /** The user typed into the pane while the offer was up. */
  onTyped: () => void;
}

interface Mounted {
  handle: ActionBannerHandle;
  cb: ContinueOfferCallbacks;
  onKey: (e: KeyboardEvent) => void;
}

const mounted = new WeakMap<HTMLElement, Mounted>();

/** Show (offered) or remove the Continue banner on a pane's wrapper. */
export function syncContinueOffer(
  wrapper: HTMLElement,
  offered: boolean,
  cb: ContinueOfferCallbacks,
): void {
  const cur = mounted.get(wrapper);
  if (!offered) {
    if (cur) unmount(wrapper, cur);
    return;
  }
  if (cur?.handle.isMounted()) {
    cur.cb = cb;
    return;
  }
  const entry: Mounted = {
    cb,
    onKey: (e) => {
      if (!isTyping(e)) return;
      unmount(wrapper, entry);
      entry.cb.onTyped();
    },
    handle: undefined as unknown as ActionBannerHandle,
  };
  // Clicks stay on the banner: a click on the pane under it resumes an
  // ended tab or wakes a sleeping one.
  const act = (run: () => void) => (e: MouseEvent) => {
    e.stopPropagation();
    unmount(wrapper, entry);
    run();
  };
  entry.handle = mountActionBanner({
    parent: wrapper,
    classPrefix: "pane-continue",
    role: "status",
    placement: "end",
    message: "This chat was cut off mid-reply.",
    actions: [
      {
        label: "Continue",
        kind: "continue",
        className: "btn btn-primary",
        title: `Sends "${CONTINUE_PROMPT_HINT}…" to the chat`,
        onClick: act(() => entry.cb.onContinue()),
      },
      {
        label: "Dismiss",
        kind: "dismiss",
        className: "btn btn-secondary",
        onClick: act(() => entry.cb.onDismiss()),
      },
    ],
  });
  entry.handle.element.addEventListener("click", (e) => e.stopPropagation());
  wrapper.addEventListener("keydown", entry.onKey, true);
  mounted.set(wrapper, entry);
}

function unmount(wrapper: HTMLElement, entry: Mounted): void {
  wrapper.removeEventListener("keydown", entry.onKey, true);
  entry.handle.dispose();
  if (mounted.get(wrapper) === entry) mounted.delete(wrapper);
}

/** Keys that send nothing to the chat on their own. */
const MODIFIER_KEYS = new Set([
  "Shift", "Control", "Alt", "Meta", "CapsLock", "Fn", "FnLock", "NumLock",
  "ScrollLock", "Hyper", "Super", "Symbol", "SymbolLock", "AltGraph", "OS",
]);

/**
 * A key that sends input to the chat, as the daemon's IsUserInput counts
 * it: characters, Enter, Backspace, Escape, Tab, arrows, Ctrl+key (Ctrl+C
 * too). Not: a modifier alone, a Cmd shortcut (the app's, never sent), or
 * Ctrl+L alone (the client's redraw nudge, which the daemon ignores).
 */
function isTyping(e: KeyboardEvent): boolean {
  if (e.metaKey || MODIFIER_KEYS.has(e.key) || e.key === "Unidentified" || e.key === "Dead") return false;
  if (e.ctrlKey && !e.altKey && e.key.toLowerCase() === "l") return false;
  return true;
}

/** The daemon's answer when the offer was already gone. */
const OFFER_GONE = "no Continue to answer";

/**
 * What to tell the user when a Continue could not be sent, or null when
 * there is nothing to tell: the offer was already gone (they typed, or
 * answered it elsewhere). The daemon answers in plain text.
 */
export function continueFailureText(e: unknown): string | null {
  const status = (e as { status?: unknown })?.status;
  const body = (e as { body?: unknown })?.body;
  if (typeof status === "number") {
    const text = typeof body === "string" ? body.trim() : "";
    if (status === 409 && text.includes(OFFER_GONE)) return null;
    return `Continue could not be sent: ${text || `error ${status}`}`;
  }
  if (e instanceof Error && (e.name === "TimeoutError" || e.name === "AbortError")) {
    return "Continue is taking long: the chat may still pick it up. Check it before clicking again.";
  }
  return "Continue could not be sent: the station did not answer.";
}
