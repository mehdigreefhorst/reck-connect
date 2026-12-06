// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import type { PaneArtifact } from "@proto/proto";
import { startArtifactStripPoll } from "./artifact-strip-poll";

/** An artifact link for a short test id. */
const url = (id: string) => `https://claude.ai/artifact/test-${id}`;

function art(id: string): PaneArtifact {
  return { url: url(id), title: id, updated_at: "" };
}

function titles(anchor: HTMLElement): string[] {
  return Array.from(anchor.querySelectorAll(".artifact-chip-title")).map((e) => e.textContent ?? "");
}

describe("startArtifactStripPoll", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.spyOn(console, "warn").mockImplementation(() => {});
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("paints at once, follows the daemon, and stops when told to", async () => {
    const anchor = document.createElement("div");
    let list: PaneArtifact[] = [art("a")];
    const fetchArtifacts = vi.fn(async () => list);
    const stop = startArtifactStripPoll({ anchor, fetchArtifacts, removeArtifact: vi.fn(), intervalMs: 100 });
    await vi.advanceTimersByTimeAsync(0);
    expect(titles(anchor)).toEqual(["a"]);
    list = [art("b"), art("a")];
    await vi.advanceTimersByTimeAsync(100);
    expect(titles(anchor)).toEqual(["b", "a"]);
    stop();
    list = [];
    await vi.advanceTimersByTimeAsync(500);
    expect(titles(anchor)).toEqual(["b", "a"]);
    expect(fetchArtifacts).toHaveBeenCalledTimes(2);
  });

  it("keeps what is shown when a poll fails", async () => {
    const anchor = document.createElement("div");
    let fail = false;
    const fetchArtifacts = vi.fn(async () => {
      if (fail) throw new Error("daemon restarting");
      return [art("a")];
    });
    const stop = startArtifactStripPoll({ anchor, fetchArtifacts, removeArtifact: vi.fn(), intervalMs: 100 });
    await vi.advanceTimersByTimeAsync(0);
    fail = true;
    await vi.advanceTimersByTimeAsync(100);
    expect(titles(anchor)).toEqual(["a"]);
    stop();
  });

  it("the cross removes the chip at once and stays removed while the daemon still lists it", async () => {
    const anchor = document.createElement("div");
    let release: () => void = () => {};
    const removeArtifact = vi.fn(() => new Promise<void>((resolve) => (release = resolve)));
    const stop = startArtifactStripPoll({
      anchor,
      fetchArtifacts: async () => [art("b"), art("a")],
      removeArtifact,
      intervalMs: 100,
    });
    await vi.advanceTimersByTimeAsync(0);
    anchor.querySelector<HTMLButtonElement>(".artifact-chip-remove")!.click();
    expect(titles(anchor)).toEqual(["a"]);
    expect(removeArtifact).toHaveBeenCalledWith(art("b"));
    await vi.advanceTimersByTimeAsync(100);
    expect(titles(anchor)).toEqual(["a"]);
    // The daemon confirms, but a list read earlier still holds the chip.
    release();
    await vi.advanceTimersByTimeAsync(100);
    expect(titles(anchor)).toEqual(["a"]);
    stop();
  });

  it("warns once while the daemon is down, and never runs two reads at once", async () => {
    const anchor = document.createElement("div");
    let running = 0;
    let most = 0;
    const fetchArtifacts = vi.fn(async () => {
      running++;
      most = Math.max(most, running);
      await new Promise((r) => setTimeout(r, 250)); // slower than the interval
      running--;
      throw new Error("down");
    });
    const stop = startArtifactStripPoll({ anchor, fetchArtifacts, removeArtifact: vi.fn(), intervalMs: 100 });
    await vi.advanceTimersByTimeAsync(2000);
    stop();
    expect(most).toBe(1);
    expect(fetchArtifacts.mock.calls.length).toBeGreaterThan(2);
    expect(console.warn).toHaveBeenCalledTimes(1);
  });

  it("puts the chip back when the daemon refuses the removal", async () => {
    const anchor = document.createElement("div");
    const onRemoveFailed = vi.fn();
    const stop = startArtifactStripPoll({
      anchor,
      fetchArtifacts: async () => [art("a")],
      removeArtifact: async () => {
        throw new Error("refused");
      },
      onRemoveFailed,
      intervalMs: 100,
    });
    await vi.advanceTimersByTimeAsync(0);
    anchor.querySelector<HTMLButtonElement>(".artifact-chip-remove")!.click();
    expect(titles(anchor)).toEqual([]);
    await vi.advanceTimersByTimeAsync(0);
    expect(titles(anchor)).toEqual(["a"]);
    expect(onRemoveFailed).toHaveBeenCalledTimes(1);
    stop();
  });
});
