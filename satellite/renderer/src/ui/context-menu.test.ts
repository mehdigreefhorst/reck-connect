// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { closeContextMenu, showContextMenu } from "./context-menu";

const menu = () => document.querySelector<HTMLElement>(".context-menu");
const button = (id: string) => document.querySelector<HTMLButtonElement>(`.context-menu button[data-action="${id}"]`);
const flush = () => new Promise((r) => setTimeout(r, 0));

describe("showContextMenu", () => {
  afterEach(() => closeContextMenu());

  it("renders items with labels, danger and disabled states and separators", () => {
    showContextMenu(10, 20, [
      { id: "a", label: "Alpha", onSelect: () => {} },
      { separator: true },
      { id: "b", label: "Bravo", danger: true, onSelect: () => {} },
      { id: "c", label: "Charlie", disabled: true, onSelect: () => {} },
    ]);
    expect(menu()).not.toBeNull();
    expect(menu()!.getAttribute("role")).toBe("menu");
    expect(button("a")!.textContent).toBe("Alpha");
    expect(button("b")!.classList.contains("danger")).toBe(true);
    expect(button("c")!.disabled).toBe(true);
    expect(menu()!.querySelectorAll(".context-menu-separator")).toHaveLength(1);
    expect(menu()!.style.left).toBe("10px");
    expect(menu()!.style.top).toBe("20px");
  });

  it("runs the chosen item and closes", () => {
    const onSelect = vi.fn();
    showContextMenu(0, 0, [{ id: "a", label: "Alpha", onSelect }]);
    button("a")!.click();
    expect(onSelect).toHaveBeenCalledOnce();
    expect(menu()).toBeNull();
  });

  it("ignores a disabled item and stays open", () => {
    const onSelect = vi.fn();
    showContextMenu(0, 0, [{ id: "c", label: "Charlie", disabled: true, onSelect }]);
    button("c")!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    expect(onSelect).not.toHaveBeenCalled();
    expect(menu()).not.toBeNull();
  });

  it("closes on Escape and on a click outside", async () => {
    showContextMenu(0, 0, [{ id: "a", label: "Alpha", onSelect: () => {} }]);
    await flush();
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
    expect(menu()).toBeNull();

    showContextMenu(0, 0, [{ id: "a", label: "Alpha", onSelect: () => {} }]);
    await flush();
    document.body.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    expect(menu()).toBeNull();
  });

  it("closes on a click on its padding or a separator, as the rail's menu always did", () => {
    showContextMenu(0, 0, [{ id: "a", label: "Alpha", onSelect: () => {} }, { separator: true }]);
    menu()!.querySelector<HTMLElement>(".context-menu-separator")!.click();
    expect(menu()).toBeNull();
    const onSelect = vi.fn();
    showContextMenu(0, 0, [{ id: "a", label: "Alpha", onSelect }]);
    menu()!.click();
    expect(menu()).toBeNull();
    expect(onSelect).not.toHaveBeenCalled();
  });

  it("takes Escape for itself while open, and lets it through otherwise", async () => {
    const below = vi.fn();
    window.addEventListener("keydown", below);
    try {
      showContextMenu(0, 0, [{ id: "a", label: "Alpha", onSelect: () => {} }]);
      await flush();
      window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
      expect(menu()).toBeNull();
      expect(below).not.toHaveBeenCalled(); // it closed the menu: not passed on

      window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
      expect(below).toHaveBeenCalledTimes(1); // no menu: untouched

      // A menu something else took off the page does not swallow Escape.
      showContextMenu(0, 0, [{ id: "a", label: "Alpha", onSelect: () => {} }]);
      await flush();
      menu()!.remove();
      window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
      expect(below).toHaveBeenCalledTimes(2);

      // Other keys always pass.
      showContextMenu(0, 0, [{ id: "a", label: "Alpha", onSelect: () => {} }]);
      await flush();
      window.dispatchEvent(new KeyboardEvent("keydown", { key: "a" }));
      expect(below).toHaveBeenCalledTimes(3);
      expect(menu()).not.toBeNull();
    } finally {
      window.removeEventListener("keydown", below);
    }
  });

  it("keeps one menu at a time", () => {
    showContextMenu(0, 0, [{ id: "a", label: "Alpha", onSelect: () => {} }]);
    showContextMenu(5, 5, [{ id: "b", label: "Bravo", onSelect: () => {} }]);
    expect(document.querySelectorAll(".context-menu")).toHaveLength(1);
    expect(button("b")).not.toBeNull();
  });

  it("stays inside the viewport", () => {
    Object.defineProperty(window, "innerWidth", { configurable: true, value: 300 });
    Object.defineProperty(window, "innerHeight", { configurable: true, value: 200 });
    const rect = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue({
      width: 180, height: 100, top: 0, left: 0, right: 180, bottom: 100, x: 0, y: 0, toJSON: () => ({}),
    } as DOMRect);
    showContextMenu(290, 190, [{ id: "a", label: "Alpha", onSelect: () => {} }]);
    expect(parseInt(menu()!.style.left, 10)).toBeLessThanOrEqual(300 - 180);
    expect(parseInt(menu()!.style.top, 10)).toBeLessThanOrEqual(200 - 100);
    expect(parseInt(menu()!.style.left, 10)).toBeGreaterThanOrEqual(0);
    rect.mockRestore();
  });
});
