import { describe, it, expect, vi } from "vitest";
import { syncSleepOverlays } from "./sleep-overlays";

function fakeController(sleeping: string[] = []) {
  const set = new Set(sleeping);
  return {
    set,
    openSleeping: vi.fn(async (id: string, _onWake: () => void) => {
      set.add(id);
    }),
    closeSleeping: vi.fn((id: string) => {
      set.delete(id);
    }),
    isSleeping: (id: string) => set.has(id),
    setSleepReason: vi.fn((_id: string, _text: string | null) => {}),
  };
}

describe("syncSleepOverlays", () => {
  it("opens the transcript for a Claude pane that is asleep", () => {
    const c = fakeController();
    syncSleepOverlays({
      panes: [{ paneId: "a", kind: "claude" }, { paneId: "b", kind: "claude" }],
      isHibernated: (id) => id === "a",
      controller: c,
      onWake: vi.fn(),
    });
    expect(c.openSleeping).toHaveBeenCalledTimes(1);
    expect(c.openSleeping.mock.calls[0][0]).toBe("a");
    expect(c.closeSleeping).not.toHaveBeenCalled();
  });

  it("does not reopen one that is already showing", () => {
    const c = fakeController(["a"]);
    syncSleepOverlays({
      panes: [{ paneId: "a", kind: "claude" }],
      isHibernated: () => true,
      controller: c,
      onWake: vi.fn(),
    });
    expect(c.openSleeping).not.toHaveBeenCalled();
  });

  it("removes the transcript once the pane is awake", () => {
    const c = fakeController(["a"]);
    syncSleepOverlays({
      panes: [{ paneId: "a", kind: "claude" }],
      isHibernated: () => false,
      controller: c,
      onWake: vi.fn(),
    });
    expect(c.closeSleeping).toHaveBeenCalledWith("a");
  });

  it("ignores shell and codex panes", () => {
    const c = fakeController();
    syncSleepOverlays({
      panes: [{ paneId: "s", kind: "shell" }, { paneId: "x", kind: "codex" }],
      isHibernated: () => true,
      controller: c,
      onWake: vi.fn(),
    });
    expect(c.openSleeping).not.toHaveBeenCalled();
  });

  it("passes the pane id through when the user asks to wake it", () => {
    const c = fakeController();
    const onWake = vi.fn();
    syncSleepOverlays({
      panes: [{ paneId: "a", kind: "claude" }],
      isHibernated: () => true,
      controller: c,
      onWake,
    });
    c.openSleeping.mock.calls[0][1]();
    expect(onWake).toHaveBeenCalledWith("a");
  });

  it("shows why each sleeping pane is asleep", () => {
    const c = fakeController(["b"]);
    syncSleepOverlays({
      panes: [
        { paneId: "a", kind: "claude" },
        { paneId: "b", kind: "claude" },
        { paneId: "c", kind: "claude" },
      ],
      isHibernated: (id) => id !== "c",
      sleepReason: (id) => (id === "a" ? "Asleep since 09:23" : null),
      controller: c,
      onWake: vi.fn(),
    });
    expect(c.setSleepReason).toHaveBeenCalledWith("a", "Asleep since 09:23");
    expect(c.setSleepReason).toHaveBeenCalledWith("b", null);
    expect(c.setSleepReason).not.toHaveBeenCalledWith("c", expect.anything());
  });
});
