// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach } from "vitest";
import { mountActionBanner } from "./action-banner";

describe("mountActionBanner", () => {
  let parent: HTMLElement;
  beforeEach(() => {
    document.body.innerHTML = "";
    parent = document.createElement("div");
    parent.appendChild(document.createElement("p"));
    document.body.appendChild(parent);
  });

  it("builds message and actions under one class prefix, first in the parent", () => {
    const go = vi.fn();
    const h = mountActionBanner({
      parent,
      classPrefix: "x",
      message: "Something happened.",
      actions: [
        { label: "Go", kind: "go", onClick: go, className: "btn btn-primary", title: "Do it" },
        { label: "Later", kind: "later", onClick: vi.fn() },
      ],
    });
    expect(parent.firstElementChild).toBe(h.element);
    expect(h.element.className).toBe("x-banner");
    expect(h.element.getAttribute("role")).toBe("alert");
    expect(h.element.querySelector(".x-message")?.textContent).toBe("Something happened.");
    const btn = h.element.querySelector<HTMLButtonElement>(".x-action.x-go")!;
    expect(btn.type).toBe("button");
    expect(btn.classList.contains("btn-primary")).toBe(true);
    expect(btn.title).toBe("Do it");
    btn.click();
    expect(go).toHaveBeenCalledTimes(1);
    expect(h.element.querySelectorAll(".x-actions > .x-action")).toHaveLength(2);
  });

  it("can go last and be a polite status; dispose removes it once", () => {
    const h = mountActionBanner({
      parent,
      classPrefix: "y",
      message: "m",
      actions: [],
      placement: "end",
      role: "status",
    });
    expect(parent.lastElementChild).toBe(h.element);
    expect(h.element.getAttribute("role")).toBe("status");
    expect(h.isMounted()).toBe(true);
    h.dispose();
    h.dispose();
    expect(h.isMounted()).toBe(false);
    expect(parent.querySelector(".y-banner")).toBeNull();
  });
});
