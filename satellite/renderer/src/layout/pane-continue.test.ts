import { describe, it, expect } from "vitest";
import type { Pane } from "@proto/proto";
import type { HostRef } from "../host";
import { PaneContinueStore } from "./pane-continue";

const station = "station" as HostRef;
const local = "local" as HostRef;

function pane(id: string, offered?: boolean): Pane {
  return { id, kind: "claude", state: "running", stoplight: "gray", continue_offered: offered } as Pane;
}

describe("PaneContinueStore", () => {
  it("follows the daemon's continue_offered per host and reports changes", () => {
    const s = new PaneContinueStore();
    expect(s.update(station, [pane("a", true), pane("b")])).toBe(true);
    expect(s.offered("a")).toBe(true);
    expect(s.offered("b")).toBe(false);
    expect(s.update(station, [pane("a", true), pane("b")])).toBe(false);
    expect(s.update(local, [pane("c", true)])).toBe(true);
    expect(s.update(station, [pane("b")])).toBe(true);
    expect(s.offered("a")).toBe(false);
    expect(s.offered("c")).toBe(true);
  });

  it("a local answer hides it until the daemon agrees; a failed one waits for the next poll", () => {
    const s = new PaneContinueStore();
    s.update(station, [pane("a", true)]);
    s.answer("a");
    expect(s.offered("a")).toBe(false);
    // A poll that left before the click still says offered: stays hidden.
    expect(s.update(station, [pane("a", true)])).toBe(false);
    expect(s.offered("a")).toBe(false);
    // The answer failed: hidden until a poll says the daemon offers it again.
    s.unanswer("a");
    expect(s.offered("a")).toBe(false);
    expect(s.update(station, [pane("a", true)])).toBe(true);
    expect(s.offered("a")).toBe(true);
    s.answer("a");
    s.update(station, [pane("a")]);
    // Settled: a later offer (another restart) shows again.
    s.update(station, [pane("a", true)]);
    expect(s.offered("a")).toBe(true);
  });
});
