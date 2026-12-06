// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach } from "vitest";
import { syncContinueOffer, continueFailureText, CONTINUE_PROMPT_HINT } from "./continue-offer";

function cbs() {
  return { onContinue: vi.fn(), onDismiss: vi.fn(), onTyped: vi.fn() };
}

describe("syncContinueOffer", () => {
  let wrapper: HTMLElement;
  beforeEach(() => {
    document.body.innerHTML = "";
    wrapper = document.createElement("div");
    wrapper.appendChild(document.createElement("textarea"));
    document.body.appendChild(wrapper);
  });

  const banner = () => wrapper.querySelector<HTMLElement>(".pane-continue-banner");
  const button = (kind: string) => wrapper.querySelector<HTMLButtonElement>(`.pane-continue-${kind}`);

  it("shows one Continue banner while offered and removes it when not", () => {
    const cb = cbs();
    syncContinueOffer(wrapper, true, cb);
    syncContinueOffer(wrapper, true, cb);
    expect(wrapper.querySelectorAll(".pane-continue-banner")).toHaveLength(1);
    expect(button("continue")?.textContent).toBe("Continue");
    expect(button("continue")?.classList.contains("btn-primary")).toBe(true);
    expect(button("continue")?.title).toContain(CONTINUE_PROMPT_HINT);
    expect(button("dismiss")?.classList.contains("btn-secondary")).toBe(true);
    syncContinueOffer(wrapper, false, cb);
    expect(banner()).toBeNull();
  });

  it("sends nothing on its own; the click sends, once", () => {
    const cb = cbs();
    syncContinueOffer(wrapper, true, cb);
    expect(cb.onContinue).not.toHaveBeenCalled();
    button("continue")!.click();
    expect(cb.onContinue).toHaveBeenCalledTimes(1);
    // Gone at once, without waiting for the daemon.
    expect(banner()).toBeNull();
  });

  it("clicks do not reach the pane underneath", () => {
    const paneClick = vi.fn();
    wrapper.addEventListener("click", paneClick);
    const cb = cbs();
    syncContinueOffer(wrapper, true, cb);
    button("dismiss")!.click();
    expect(cb.onDismiss).toHaveBeenCalledTimes(1);
    expect(paneClick).not.toHaveBeenCalled();
    expect(banner()).toBeNull();
  });

  it("typing in the pane drops it; modifier keys and shortcuts do not", () => {
    const cb = cbs();
    syncContinueOffer(wrapper, true, cb);
    const ta = wrapper.querySelector("textarea")!;
    ta.dispatchEvent(new KeyboardEvent("keydown", { key: "Shift", bubbles: true }));
    ta.dispatchEvent(new KeyboardEvent("keydown", { key: "c", metaKey: true, bubbles: true }));
    expect(cb.onTyped).not.toHaveBeenCalled();
    expect(banner()).not.toBeNull();
    ta.dispatchEvent(new KeyboardEvent("keydown", { key: "h", bubbles: true }));
    expect(cb.onTyped).toHaveBeenCalledTimes(1);
    expect(banner()).toBeNull();
    // No banner, no more reports.
    ta.dispatchEvent(new KeyboardEvent("keydown", { key: "i", bubbles: true }));
    expect(cb.onTyped).toHaveBeenCalledTimes(1);
  });

  it("counts what the daemon counts as typing: Ctrl+C, Escape, arrows, Tab", () => {
    for (const init of [
      { key: "c", ctrlKey: true },
      { key: "Escape" },
      { key: "ArrowUp" },
      { key: "Tab" },
    ]) {
      const cb = cbs();
      syncContinueOffer(wrapper, true, cb);
      wrapper
        .querySelector("textarea")!
        .dispatchEvent(new KeyboardEvent("keydown", { ...init, bubbles: true }));
      expect(cb.onTyped, JSON.stringify(init)).toHaveBeenCalledTimes(1);
      expect(banner()).toBeNull();
    }
    // Not typing: modifier keys alone, Cmd shortcuts, the Ctrl+L redraw.
    const cb = cbs();
    syncContinueOffer(wrapper, true, cb);
    const ta = wrapper.querySelector("textarea")!;
    for (const init of [{ key: "Control" }, { key: "Alt" }, { key: "v", metaKey: true }, { key: "l", ctrlKey: true }]) {
      ta.dispatchEvent(new KeyboardEvent("keydown", { ...init, bubbles: true }));
    }
    expect(cb.onTyped).not.toHaveBeenCalled();
    expect(banner()).not.toBeNull();
  });

  it("uses the latest callbacks", () => {
    const first = cbs();
    const second = cbs();
    syncContinueOffer(wrapper, true, first);
    syncContinueOffer(wrapper, true, second);
    button("continue")!.click();
    expect(first.onContinue).not.toHaveBeenCalled();
    expect(second.onContinue).toHaveBeenCalledTimes(1);
  });
});

describe("continueFailureText", () => {
  it("says nothing when the offer was already gone", () => {
    expect(continueFailureText({ status: 409, body: "this chat has no Continue to answer\n" })).toBeNull();
  });

  it("passes the daemon's reason on", () => {
    expect(continueFailureText({ status: 409, body: "chat is busy\n" })).toBe(
      "Continue could not be sent: chat is busy",
    );
    expect(continueFailureText({ status: 500, body: "" })).toBe("Continue could not be sent: error 500");
  });

  it("tells a timeout from no answer", () => {
    const timeout = new Error("t");
    timeout.name = "TimeoutError";
    expect(continueFailureText(timeout)).toMatch(/taking long/);
    expect(continueFailureText(new TypeError("Failed to fetch"))).toMatch(/did not answer/);
  });
});
