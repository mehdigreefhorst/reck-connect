import { describe, expect, it, vi } from "vitest";
import type { InboxSenderInfo } from "@proto/proto";
import { renderSenderWaits, waitSelect } from "./wait-select";

describe("wait select", () => {
  it("offers the default and the usual waits, with the current one selected", () => {
    const s = waitSelect(undefined, 10, vi.fn());
    const opts = [...s.options].map((o) => o.textContent);
    expect(opts[0]).toBe("Default (10 s)");
    expect(opts).toContain("1 s");
    expect(opts).toContain("5 min");
    expect(s.value).toBe("0");
    expect(waitSelect(2, 10, vi.fn()).value).toBe("2");
  });

  it("keeps an unusual value set elsewhere", () => {
    const s = waitSelect(7, 10, vi.fn());
    expect(s.value).toBe("7");
    expect([...s.options].map((o) => o.textContent)).toContain("7 s");
  });

  it("reports the chosen seconds, 0 for the default", () => {
    const onChange = vi.fn();
    const s = waitSelect(2, 10, onChange);
    s.value = "0";
    s.dispatchEvent(new Event("change"));
    expect(onChange).toHaveBeenCalledWith(0);
    s.value = "30";
    s.dispatchEvent(new Event("change"));
    expect(onChange).toHaveBeenCalledWith(30);
  });
});

describe("sender waits", () => {
  const snd = (over: Partial<InboxSenderInfo> = {}): InboxSenderInfo => ({
    id: "snd-1",
    label: '<b>forge</b> (direct)',
    scopes: ["@"],
    owner: "",
    ...over,
  });

  it("lists each key by label as text, with its own wait", () => {
    const onChange = vi.fn();
    const el = renderSenderWaits([snd({ wait_seconds: 1 })], 10, onChange);
    expect(el.querySelector("b")).toBeNull();
    expect(el.textContent).toContain("<b>forge</b> (direct)");
    const s = el.querySelector("select") as HTMLSelectElement;
    expect(s.value).toBe("1");
    s.value = "0";
    s.dispatchEvent(new Event("change"));
    expect(onChange).toHaveBeenCalledWith("snd-1", 0);
  });

  it("says when there are no keys", () => {
    expect(renderSenderWaits([], 10, vi.fn()).textContent).toContain("No sender keys");
  });
});
