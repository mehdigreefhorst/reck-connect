import { describe, expect, it } from "vitest";
import { parseWindows, placeOn, type Rect } from "./window-state";

const bounds: Rect = { x: 100, y: 80, width: 1200, height: 800 };
const left: Rect = { x: 0, y: 25, width: 1920, height: 1055 };
const right: Rect = { x: 1920, y: 0, width: 2560, height: 1440 };

describe("parseWindows", () => {
  it("reads what was saved", () => {
    const saved = [
      { content: { kind: "project", id: "x" }, bounds, fullScreen: false, view: { railMode: "mini" } },
      { content: { kind: "orchestrator", id: "main" }, bounds: { ...bounds, x: 2000 }, fullScreen: true, view: null },
    ];
    expect(parseWindows(saved)).toEqual(saved);
  });

  it.each([null, undefined, "x", 3, {}, [], [null], [{ bounds }], [{ content: { kind: "pane" }, bounds }]])(
    "gives nothing for %j",
    (raw) => expect(parseWindows(raw)).toEqual([]),
  );

  it("drops a window without usable bounds and keeps the rest", () => {
    const ok = { content: { kind: "none" }, bounds, fullScreen: false, view: null };
    expect(parseWindows([{ ...ok, bounds: { ...bounds, width: Number.NaN } }, { ...ok, bounds: { ...bounds, height: -5 } }, ok])).toEqual([ok]);
  });

  it("never restores the same content twice", () => {
    const w = { content: { kind: "project", id: "x" }, bounds, fullScreen: false, view: null };
    expect(parseWindows([w, w]).map((s) => s.content)).toEqual([{ kind: "project", id: "x" }, { kind: "none" }]);
  });

  it("stops at a dozen", () => {
    const w = { content: { kind: "none" }, bounds, fullScreen: false, view: null };
    expect(parseWindows(Array.from({ length: 40 }, () => w))).toHaveLength(12);
  });
});

describe("placeOn", () => {
  it("leaves a window where it is while its screen is there", () => {
    expect(placeOn(bounds, [left, right])).toEqual(bounds);
    const onRight = { ...bounds, x: 2500 };
    expect(placeOn(onRight, [left, right])).toEqual(onRight);
  });

  it("moves it to the first screen when its own is gone", () => {
    const onRight = { ...bounds, x: 2500, y: 200 };
    const placed = placeOn(onRight, [left]);
    expect(placed).toEqual({ x: 360, y: 153, width: 1200, height: 800 });
  });

  it("shrinks one too big for the screen it moves to", () => {
    expect(placeOn({ x: 5000, y: 0, width: 2500, height: 1400 }, [left])).toEqual(left);
  });

  it("moves one that only peeks in, so its title bar can be grabbed", () => {
    expect(placeOn({ ...bounds, x: 1900 }, [left]).x).toBe(360);
    expect(placeOn({ ...bounds, y: 1070 }, [left]).y).toBe(153);
    expect(placeOn({ ...bounds, y: -600 }, [left]).y).toBe(153);
  });

  it("keeps the place when no screen is known", () => {
    expect(placeOn(bounds, [])).toEqual(bounds);
  });
});
