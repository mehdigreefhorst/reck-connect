import { describe, expect, it, vi } from "vitest";
import { ThisWindow, type WindowSnapshot } from "./this-window";

const snap = (over: Partial<WindowSnapshot> = {}): WindowSnapshot => ({
  content: { kind: "none" }, lead: true, count: 1, orchestratorsElsewhere: [], marks: [], ...over,
});

describe("ThisWindow", () => {
  it("on its own (no bridge) leads and is granted whatever it asks first", () => {
    const w = new ThisWindow(undefined);
    expect(w.state.lead).toBe(true);
    expect(w.takeProject("x")).toBe(true);
    expect(w.takeFirstProject(["x", "y"])).toBe("x");
    expect(w.takeFirstProject([])).toBeNull();
    expect(w.claimOrchestrator(["main"], true)).toEqual({ id: "main", show: null });
    expect(w.mayShow("main", "m|1")).toBe(true);
  });

  it("asks main for a project and jumps when another window has it", () => {
    const claim = vi.fn(() => ({ granted: null, show: null }));
    const w = new ThisWindow({ state: () => snap(), claim });
    expect(w.takeProject("x")).toBe(false);
    expect(claim).toHaveBeenCalledWith([{ kind: "project", id: "x" }], true);
  });

  it("does not jump when it only looks for a free project", () => {
    const claim = vi.fn(() => ({ granted: { kind: "project" as const, id: "y" }, show: null }));
    const w = new ThisWindow({ state: () => snap(), claim });
    expect(w.takeFirstProject(["x", "y"])).toBe("y");
    expect(claim).toHaveBeenCalledWith([{ kind: "project", id: "x" }, { kind: "project", id: "y" }], false);
  });

  it("follows the state main sends", () => {
    let push: (s: WindowSnapshot) => void = () => {};
    const w = new ThisWindow({ state: () => snap(), onChanged: (cb) => { push = cb; } });
    const seen = vi.fn();
    w.onChange(seen);
    push(snap({ lead: false, count: 2, marks: ["main"] }));
    expect(w.state).toMatchObject({ lead: false, count: 2, marks: ["main"] });
    expect(seen).toHaveBeenCalledOnce();
  });
});

describe("this window's own view settings", () => {
  it("come from main and go back as they change, the rest kept", () => {
    const saveView = vi.fn();
    const w = new ThisWindow({ state: () => ({ ...snap(), view: { railMode: "mini" } }), saveView });
    expect(w.view("railMode")).toBe("mini");
    expect(w.view("orchestrate")).toBeUndefined();
    w.setView("orchestrate", { ratio: 0.5 });
    expect(saveView).toHaveBeenCalledWith({ railMode: "mini", orchestrate: { ratio: 0.5 } });
  });

  it("are empty on its own", () => {
    const w = new ThisWindow(undefined);
    w.setView("railMode", "mini");
    expect(w.view("railMode")).toBe("mini");
  });
});
