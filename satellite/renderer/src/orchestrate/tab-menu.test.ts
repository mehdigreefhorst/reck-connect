import { describe, expect, it, vi } from "vitest";
import type { ContextMenuAction, ContextMenuItem } from "../ui/context-menu";
import { orchestratorBarMenu, orchestratorTabMenu, type OrchMenuHandlers } from "./tab-menu";

const handlers = (): OrchMenuHandlers => ({
  settings: vi.fn(),
  create: vi.fn(),
  close: vi.fn(),
  open: vi.fn(),
  hide: vi.fn(),
  show: vi.fn(),
  newWindow: vi.fn(),
});
const actions = (items: ContextMenuItem[]) => items.filter((i): i is ContextMenuAction => !("separator" in i));

describe("orchestratorTabMenu", () => {
  it("offers exactly Settings…, Open in new window, New orchestrator…, Hide orchestrator, Close orchestrator, in that order", () => {
    const h = handlers();
    const items = orchestratorTabMenu({ id: "o-0000000b", first: false }, h);
    expect(items.map((i) => ("label" in i ? i.label : "—"))).toEqual(["Settings…", "Open in new window", "New orchestrator…", "Hide orchestrator", "Close orchestrator"]);
    actions(items).forEach((i) => i.onSelect());
    expect(h.settings).toHaveBeenCalledWith("o-0000000b");
    expect(h.newWindow).toHaveBeenCalledWith("o-0000000b");
    expect(h.create).toHaveBeenCalledOnce();
    expect(h.hide).toHaveBeenCalledWith("o-0000000b");
    expect(h.close).toHaveBeenCalledWith("o-0000000b");
    expect(actions(items)[4].disabled).toBeFalsy();
  });

  it("greys out Close on the first orchestrator, but it can be hidden", () => {
    const items = actions(orchestratorTabMenu({ id: "main", first: true }, handlers()));
    expect(items[3]).toMatchObject({ label: "Hide orchestrator" });
    expect(items[3].disabled).toBeFalsy();
    expect(items[4]).toMatchObject({ label: "Close orchestrator", disabled: true });
    expect(items[4].title).toMatch(/first/i);
  });
});

describe("orchestratorBarMenu", () => {
  it("offers New orchestrator… alone when none is closed", () => {
    const h = handlers();
    const items = orchestratorBarMenu([], h);
    expect(items.map((i) => ("label" in i ? i.label : "—"))).toEqual(["New orchestrator…"]);
    actions(items)[0].onSelect();
    expect(h.create).toHaveBeenCalledOnce();
  });

  it("adds one Open item per closed orchestrator", () => {
    const h = handlers();
    const items = orchestratorBarMenu([{ id: "o-1", name: "Research" }, { id: "o-2", name: "Ops" }], h);
    expect(items.map((i) => ("label" in i ? i.label : "—"))).toEqual(["New orchestrator…", "—", "Open Research", "Open Ops"]);
    actions(items)[2].onSelect();
    expect(h.open).toHaveBeenCalledWith("o-2");
  });

  it("offers Show for each hidden orchestrator before the closed ones", () => {
    const h = handlers();
    const items = orchestratorBarMenu([{ id: "o-1", name: "Research" }], h, [{ id: "main", name: "Orchestrator" }]);
    expect(items.map((i) => ("label" in i ? i.label : "—"))).toEqual(["New orchestrator…", "—", "Show Orchestrator", "—", "Open Research"]);
    actions(items)[1].onSelect();
    expect(h.show).toHaveBeenCalledWith("main");
  });
});
