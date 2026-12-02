// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach, type Mock } from "vitest";
import {
  createTranscriptController,
  type TranscriptController,
  type TranscriptApi,
} from "./TranscriptController";
import { HttpError, type TranscriptChunk } from "@client-core/api/client";
import { ensureHistoryButton } from "../ui/paneControls";
import type { SessionsListResponse } from "@proto/proto";

// Integration tests for the FULL open → resolve → tail → render flow,
// including every failure path a live session hit silently before:
// no session resolvable, stale tab sessionId (404), fetch errors.
// The controller must always leave something visible in the overlay.

const SID = "aeeea9b7-d60c-4f33-9254-b834bebc2d76";
const SID2 = "bbbbbbbb-1111-4222-8333-444444444444";

const userLine = (text: string) =>
  JSON.stringify({
    isSidechain: false,
    type: "user",
    message: { role: "user", content: text },
    uuid: "u1",
  }) + "\n";

/** One assistant line, the mirror of `userLine` above. */
const assistantLine = (text: string) =>
  JSON.stringify({
    isSidechain: false,
    type: "assistant",
    message: { role: "assistant", content: [{ type: "text", text }] },
    uuid: "a1",
  }) + "\n";

function chunk(c: string, next: number, more = false): TranscriptChunk {
  return { chunk: c, nextOffset: next, hasMore: more };
}

interface FakeDeps {
  wrapper: HTMLElement;
  kind: string;
  sessionId?: string;
  listSessions: TranscriptApi["listSessions"] & Mock;
  getTranscript: TranscriptApi["getTranscript"] & Mock;
  log: Mock;
}

function makeDeps(over: Partial<FakeDeps> = {}): FakeDeps {
  const wrapper = document.createElement("div");
  document.body.appendChild(wrapper);
  return {
    wrapper,
    kind: "claude",
    sessionId: undefined,
    listSessions: vi.fn(async (): Promise<SessionsListResponse> => ({ sessions: [] })),
    getTranscript: vi.fn(async () => chunk("", 0)),
    log: vi.fn(),
    ...over,
  };
}

function makeController(d: FakeDeps): TranscriptController {
  return createTranscriptController({
    resolvePane: (paneId) =>
      paneId === "p_1"
        ? { wrapper: d.wrapper, kind: d.kind, host: "station", title: "my-pane", sessionId: d.sessionId }
        : null,
    projectId: () => "proj",
    api: () => ({
      listSessions: d.listSessions,
      getTranscript: d.getTranscript,
    }),
    intervalMs: 1000,
    log: d.log,
  });
}

const overlay = (d: FakeDeps) => d.wrapper.querySelector(".transcript-view");
const statusText = (d: FakeDeps) =>
  (d.wrapper.querySelector(".transcript-status") as HTMLElement | null)?.textContent ?? "";

describe("TranscriptController", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    document.body.innerHTML = "";
    vi.useRealTimers();
  });

  it("opens, resolves via the tab sessionId, tails, and renders turns", async () => {
    const d = makeDeps({
      sessionId: SID,
      getTranscript: vi.fn(async () => chunk(userLine("hello from the transcript"), 42)),
    });
    const c = makeController(d);
    await c.toggle("p_1");
    await vi.advanceTimersByTimeAsync(0);

    expect(overlay(d)).not.toBeNull();
    expect(d.listSessions).not.toHaveBeenCalled(); // tab id wins, no round-trip
    expect(d.getTranscript).toHaveBeenCalledWith("proj", SID, 0);
    expect(d.wrapper.textContent).toContain("hello from the transcript");
    // live state → banner hidden
    const status = d.wrapper.querySelector(".transcript-status") as HTMLElement;
    expect(status.classList.contains("transcript-status--hidden")).toBe(true);
    expect(c.isOpen("p_1")).toBe(true);
  });

  it("lights the pane's history clock while open and dims it on close", async () => {
    const d = makeDeps({ sessionId: SID });
    // The pane's control stack + clock exist before the overlay opens.
    const btn = ensureHistoryButton(d.wrapper, { icon: "<svg></svg>", onToggle: () => {} });
    const c = makeController(d);

    await c.toggle("p_1");
    expect(btn.getAttribute("aria-pressed")).toBe("true");

    await c.toggle("p_1"); // toggle off
    expect(btn.getAttribute("aria-pressed")).toBe("false");
  });

  it("falls back to listSessions when the tab has no sessionId", async () => {
    const d = makeDeps({
      listSessions: vi.fn(async () => ({
        sessions: [
          { session_id: SID, name: "s", cwd: "/", created_at: "", last_active_at: "", last_pane_id: "p_1", was_live: true },
        ],
      })),
      getTranscript: vi.fn(async () => chunk(userLine("via list"), 9)),
    });
    const c = makeController(d);
    await c.toggle("p_1");
    await vi.advanceTimersByTimeAsync(0);
    expect(d.getTranscript).toHaveBeenCalledWith("proj", SID, 0);
    expect(d.wrapper.textContent).toContain("via list");
    expect(c.isOpen("p_1")).toBe(true);
  });

  it("shows a visible 'no session' state instead of silently doing nothing", async () => {
    const d = makeDeps(); // no tab sessionId, empty session list
    const c = makeController(d);
    await c.toggle("p_1");
    await vi.advanceTimersByTimeAsync(0);
    expect(overlay(d)).not.toBeNull(); // the overlay MUST appear
    expect(statusText(d)).toMatch(/no transcript session/i);
    expect(d.getTranscript).not.toHaveBeenCalled();
  });

  it("recovers from a stale tab sessionId: 404 → re-resolve via listSessions", async () => {
    const d = makeDeps({
      sessionId: SID, // stale — the pane respawned since
      listSessions: vi.fn(async () => ({
        sessions: [
          { session_id: SID2, name: "s", cwd: "/", created_at: "", last_active_at: "", last_pane_id: "p_1", was_live: true },
        ],
      })),
      getTranscript: vi.fn(async (_p: string, sid: string) => {
        if (sid === SID) throw new HttpError(404, "Not Found", "transcript not found");
        return chunk(userLine("recovered after respawn"), 7);
      }),
    });
    const c = makeController(d);
    await c.toggle("p_1");
    // Two flushes: the 404 lands on the first tick; the re-resolve
    // chain arms a fresh 0ms tail timer that fires on the second.
    await vi.advanceTimersByTimeAsync(0);
    await vi.advanceTimersByTimeAsync(0);
    expect(d.getTranscript).toHaveBeenCalledWith("proj", SID2, 0);
    expect(d.wrapper.textContent).toContain("recovered after respawn");
  });

  it("shows a retrying error state on fetch failure and clears it on recovery", async () => {
    const d = makeDeps({
      sessionId: SID,
      getTranscript: vi
        .fn()
        .mockRejectedValueOnce(new HttpError(502, "Bad Gateway", "upstream"))
        .mockResolvedValue(chunk(userLine("back alive"), 5)),
    });
    const c = makeController(d);
    await c.toggle("p_1");
    await vi.advanceTimersByTimeAsync(0);
    expect(statusText(d)).toMatch(/502/);
    expect(statusText(d)).toMatch(/retrying/i);

    await vi.advanceTimersByTimeAsync(1000);
    expect(d.wrapper.textContent).toContain("back alive");
    const status = d.wrapper.querySelector(".transcript-status") as HTMLElement;
    expect(status.classList.contains("transcript-status--hidden")).toBe(true);
  });

  it("shows an empty state when the transcript has no chat turns", async () => {
    const d = makeDeps({
      sessionId: SID,
      getTranscript: vi.fn(async () =>
        chunk('{"type":"custom-title","customTitle":"x"}\n', 40),
      ),
    });
    const c = makeController(d);
    await c.toggle("p_1");
    await vi.advanceTimersByTimeAsync(0);
    expect(statusText(d)).toMatch(/no chat turns/i);
  });

  it("toggle closes an open overlay and stops polling", async () => {
    const d = makeDeps({ sessionId: SID });
    const c = makeController(d);
    await c.toggle("p_1");
    await vi.advanceTimersByTimeAsync(0);
    const callsWhenOpen = d.getTranscript.mock.calls.length;

    await c.toggle("p_1");
    expect(overlay(d)).toBeNull();
    expect(c.isOpen("p_1")).toBe(false);
    await vi.advanceTimersByTimeAsync(5000);
    expect(d.getTranscript.mock.calls.length).toBe(callsWhenOpen);
  });

  it("auto-closes when the wrapper leaves the DOM (project switch / pane close)", async () => {
    const d = makeDeps({ sessionId: SID });
    const c = makeController(d);
    await c.toggle("p_1");
    await vi.advanceTimersByTimeAsync(0);
    expect(c.isOpen("p_1")).toBe(true);

    d.wrapper.remove(); // layout rebuild
    await vi.advanceTimersByTimeAsync(1000); // next poll notices
    expect(c.isOpen("p_1")).toBe(false);
  });

  it("is a no-op for non-claude panes and unknown panes", async () => {
    const d = makeDeps({ kind: "shell" });
    const c = makeController(d);
    await c.toggle("p_1");
    expect(overlay(d)).toBeNull();
    await c.toggle("p_unknown");
    expect(c.isOpen("p_unknown")).toBe(false);
  });

  it("logs the lifecycle: open, session resolution, first chunk, close", async () => {
    const d = makeDeps({
      sessionId: SID,
      getTranscript: vi.fn(async () => chunk(userLine("x"), 3)),
    });
    const c = makeController(d);
    await c.toggle("p_1");
    await vi.advanceTimersByTimeAsync(0);
    await c.toggle("p_1");
    const logged = d.log.mock.calls.map((call) => String(call[0])).join("\n");
    expect(logged).toMatch(/open pane=p_1/);
    expect(logged).toMatch(/session resolved .*via=tab/);
    expect(logged).toMatch(/first chunk/);
    expect(logged).toMatch(/closed pane=p_1 reason=toggle/);
  });

  it("exposes the open view for the search subsystem", async () => {
    const d = makeDeps({ sessionId: SID });
    const c = makeController(d);
    expect(c.get("p_1")).toBeNull();
    await c.toggle("p_1");
    expect(c.get("p_1")?.view.body.classList.contains("transcript-body")).toBe(true);
  });

  // Local images in assistant markdown. The controller drives the REAL view
  // (and through it the real MarkdownRenderer), so these cover the whole
  // option chain: deps.imageBaseDir → view → renderer → enhanceLocalImages.
  describe("local images", () => {
    afterEach(() => {
      delete (window as unknown as { reckAPI?: unknown }).reckAPI;
    });

    /** Let the post-mount enhancement pass (a short chain of awaits ending in
     *  the imageMeta IPC) settle; the tail's own fetch resolves on the first. */
    const settle = async (): Promise<void> => {
      for (let i = 0; i < 5; i++) await vi.advanceTimersByTimeAsync(0);
    };

    const metaFor = (p: string) => ({
      ok: true as const,
      resolvedPath: p,
      url: `reck-img://local/?p=${p}&v=1-1`,
      mime: "image/png",
      byteSize: 1,
      mtimeMs: 1,
    });

    it("resolves transcript images against the host's image base dir", async () => {
      const imageMeta = vi.fn(async () => metaFor("/proj/shot.png"));
      (window as unknown as { reckAPI: unknown }).reckAPI = { files: { imageMeta } };

      const d = makeDeps({
        sessionId: SID,
        getTranscript: vi.fn(async () => chunk(assistantLine("![s](./shot.png)"), 7)),
      });
      const c = createTranscriptController({
        resolvePane: (paneId) =>
          paneId === "p_1"
            ? { wrapper: d.wrapper, kind: d.kind, host: "local", title: "p", sessionId: d.sessionId }
            : null,
        projectId: () => "proj",
        api: () => ({ listSessions: d.listSessions, getTranscript: d.getTranscript }),
        imageBaseDir: (host) => (host === "station" ? null : "/proj"),
        intervalMs: 1000,
        log: d.log,
      });

      await c.toggle("p_1");
      await settle();

      expect(imageMeta).toHaveBeenCalledWith("/proj/shot.png");
      expect(d.wrapper.querySelector("img")?.getAttribute("src")).toBe(
        "reck-img://local/?p=/proj/shot.png&v=1-1",
      );
    });

    it("resolves images in every assistant text block, not just the last", async () => {
      // A turn holds one markdown container per text block, and a live
      // transcript has many. Each must get its own enhancement pass.
      const imageMeta = vi.fn(async (p: string) => metaFor(p));
      (window as unknown as { reckAPI: unknown }).reckAPI = { files: { imageMeta } };

      const d = makeDeps({
        sessionId: SID,
        getTranscript: vi.fn(async () =>
          chunk(assistantLine("![a](./a.png)") + assistantLine("![b](./b.png)"), 9),
        ),
      });
      const c = createTranscriptController({
        resolvePane: (paneId) =>
          paneId === "p_1"
            ? { wrapper: d.wrapper, kind: d.kind, host: "local", title: "p", sessionId: d.sessionId }
            : null,
        projectId: () => "proj",
        api: () => ({ listSessions: d.listSessions, getTranscript: d.getTranscript }),
        imageBaseDir: () => "/proj",
        intervalMs: 1000,
        log: d.log,
      });

      await c.toggle("p_1");
      await settle();

      const srcs = [...d.wrapper.querySelectorAll("img")].map((i) => i.getAttribute("src"));
      expect(srcs).toEqual([
        "reck-img://local/?p=/proj/a.png&v=1-1",
        "reck-img://local/?p=/proj/b.png&v=1-1",
      ]);
    });

    it("does not re-resolve an unchanged image when the tail appends a line", async () => {
      // The tail re-renders a turn on every appended JSONL line. Before the
      // block-level reuse in TranscriptView that meant tearing down and
      // re-mounting every markdown block in the turn — re-running the whole
      // enhancement chain (mermaid re-imports and re-runs; images re-issue
      // their IPC) for prose that had not changed.
      const imageMeta = vi.fn(async () => metaFor("/proj/shot.png"));
      (window as unknown as { reckAPI: unknown }).reckAPI = { files: { imageMeta } };

      let call = 0;
      const d = makeDeps({
        sessionId: SID,
        getTranscript: vi.fn(async () => {
          call += 1;
          if (call === 1) return chunk(assistantLine("![s](./shot.png)"), 7);
          if (call === 2) return chunk(assistantLine("a later line of prose"), 14);
          return chunk("", 14);
        }),
      });
      const c = createTranscriptController({
        resolvePane: (paneId) =>
          paneId === "p_1"
            ? { wrapper: d.wrapper, kind: d.kind, host: "local", title: "p", sessionId: d.sessionId }
            : null,
        projectId: () => "proj",
        api: () => ({ listSessions: d.listSessions, getTranscript: d.getTranscript }),
        imageBaseDir: () => "/proj",
        intervalMs: 1000,
        log: d.log,
      });

      await c.toggle("p_1");
      await settle();
      const img = d.wrapper.querySelector("img");
      expect(imageMeta).toHaveBeenCalledTimes(1);

      await vi.advanceTimersByTimeAsync(1000); // the tail appends a line
      await settle();

      expect(d.wrapper.textContent).toContain("a later line of prose");
      expect(imageMeta).toHaveBeenCalledTimes(1); // NOT re-resolved
      // The same <img> is still on screen, still painted.
      expect(img?.isConnected).toBe(true);
      expect(img?.getAttribute("src")).toBe("reck-img://local/?p=/proj/shot.png&v=1-1");
    });

    it("picks up a project cwd that resolves after the overlay opened", async () => {
      // The popout fills `paneProjectCwd` from a fire-and-forget fetch, so an
      // overlay can open before the anchor exists. Snapshotting the dep at
      // open would strand that overlay without one for its whole lifetime,
      // placeholdering the very paths its ⌘+click handler opens fine.
      const imageMeta = vi.fn(async (p: string) => metaFor(p));
      (window as unknown as { reckAPI: unknown }).reckAPI = { files: { imageMeta } };

      let cwd: string | null = null; // not resolved yet
      let call = 0;
      const d = makeDeps({
        sessionId: SID,
        getTranscript: vi.fn(async () => {
          call += 1;
          if (call === 1) return chunk(assistantLine("![a](./a.png)"), 7);
          if (call === 2) return chunk(assistantLine("![b](./b.png)"), 14);
          return chunk("", 14);
        }),
      });
      const c = createTranscriptController({
        resolvePane: (paneId) =>
          paneId === "p_1"
            ? { wrapper: d.wrapper, kind: d.kind, host: "local", title: "p", sessionId: d.sessionId }
            : null,
        projectId: () => "proj",
        api: () => ({ listSessions: d.listSessions, getTranscript: d.getTranscript }),
        imageBaseDir: () => cwd,
        intervalMs: 1000,
        log: d.log,
      });

      await c.toggle("p_1");
      await settle();
      expect(imageMeta).not.toHaveBeenCalled();
      expect(d.wrapper.querySelector(".reck-image-missing")).not.toBeNull();

      cwd = "/late"; // listProjects() finally lands
      await vi.advanceTimersByTimeAsync(1000);
      await settle();

      expect(imageMeta).toHaveBeenCalledWith("/late/b.png");
      expect(d.wrapper.querySelector("img")?.getAttribute("src")).toBe(
        "reck-img://local/?p=/late/b.png&v=1-1",
      );
    });

    it("placeholders transcript images on a station pane instead of fetching", async () => {
      const imageMeta = vi.fn();
      (window as unknown as { reckAPI: unknown }).reckAPI = { files: { imageMeta } };

      // makeController pins host: "station".
      const d = makeDeps({
        sessionId: SID,
        getTranscript: vi.fn(async () => chunk(assistantLine("![s](./shot.png)"), 7)),
      });
      const c = makeController(d);

      await c.toggle("p_1");
      await settle();

      expect(imageMeta).not.toHaveBeenCalled();
      expect(d.wrapper.querySelector(".reck-image-missing")).not.toBeNull();
    });
  });
});

describe("TranscriptController on sleeping panes", () => {
  const settle = async (): Promise<void> => {
    for (let i = 0; i < 6; i++) await Promise.resolve();
  };
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    document.body.innerHTML = "";
    vi.useRealTimers();
  });

  it("opens the transcript with the sleep bar and reports a wake request", async () => {
    const d = makeDeps({ sessionId: SID });
    const c = makeController(d);
    const onWake = vi.fn();
    await c.openSleeping("p_1", onWake);
    await settle();
    expect(overlay(d)).not.toBeNull();
    expect(d.wrapper.querySelector(".transcript-sleep-bar")).not.toBeNull();
    expect(c.isSleeping("p_1")).toBe(true);
    (d.wrapper.querySelector(".transcript-body") as HTMLElement).click();
    expect(onWake).toHaveBeenCalledTimes(1);
  });

  it("opening twice keeps one overlay", async () => {
    const d = makeDeps({ sessionId: SID });
    const c = makeController(d);
    await c.openSleeping("p_1", vi.fn());
    await c.openSleeping("p_1", vi.fn());
    expect(d.wrapper.querySelectorAll(".transcript-view")).toHaveLength(1);
  });

  it("the history button cannot close a sleeping pane's transcript", async () => {
    const d = makeDeps({ sessionId: SID });
    const c = makeController(d);
    await c.openSleeping("p_1", vi.fn());
    await c.toggle("p_1");
    expect(overlay(d)).not.toBeNull();
  });

  it("closeSleeping removes it once the pane is awake", async () => {
    const d = makeDeps({ sessionId: SID });
    const c = makeController(d);
    await c.openSleeping("p_1", vi.fn());
    c.closeSleeping("p_1");
    expect(overlay(d)).toBeNull();
    expect(c.isSleeping("p_1")).toBe(false);
  });

  it("closeSleeping leaves a History overlay the user opened alone", async () => {
    const d = makeDeps({ sessionId: SID });
    const c = makeController(d);
    await c.toggle("p_1");
    c.closeSleeping("p_1");
    expect(overlay(d)).not.toBeNull();
  });

  it("a History overlay the user had open becomes the sleeping view", async () => {
    const d = makeDeps({ sessionId: SID });
    const c = makeController(d);
    await c.toggle("p_1");
    await c.openSleeping("p_1", vi.fn());
    expect(d.wrapper.querySelectorAll(".transcript-view")).toHaveLength(1);
    expect(d.wrapper.querySelector(".transcript-sleep-bar")).not.toBeNull();
  });

  it("markWaking switches the bar to waking", async () => {
    const d = makeDeps({ sessionId: SID });
    const c = makeController(d);
    await c.openSleeping("p_1", vi.fn());
    c.markWaking("p_1");
    expect(d.wrapper.querySelector(".transcript-sleep-bar")?.textContent).toContain("Waking");
  });
});

describe("TranscriptController bottom-first loading", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    document.body.innerHTML = "";
    vi.useRealTimers();
  });

  const texts = (d: FakeDeps) =>
    Array.from(d.wrapper.querySelectorAll(".transcript-turn")).map((el) =>
      (el.textContent ?? "").replace(/^(You|Claude)/, "").trim(),
    );

  // A three-window transcript: [0,100) oldest, [100,200), [200,300) newest.
  function windowed(d: FakeDeps, canBackfill?: () => boolean) {
    const getTranscriptWindow = vi.fn(async (_p: string, _s: string, before?: number) => {
      if (before === undefined) return { chunk: userLine("newest"), start: 200, nextOffset: 300, hasMore: false };
      if (before === 200) return { chunk: userLine("middle"), start: 100, nextOffset: 200, hasMore: true };
      if (before === 100) return { chunk: userLine("oldest"), start: 0, nextOffset: 100, hasMore: true };
      throw new Error(`unexpected before=${before}`);
    });
    const c = createTranscriptController({
      resolvePane: (paneId) =>
        paneId === "p_1"
          ? { wrapper: d.wrapper, kind: d.kind, host: "station", title: "p", sessionId: d.sessionId }
          : null,
      projectId: () => "proj",
      api: () => ({ listSessions: d.listSessions, getTranscript: d.getTranscript, getTranscriptWindow }),
      intervalMs: 1000,
      log: d.log,
      ...(canBackfill ? { canBackfill } : {}),
    });
    return { c, getTranscriptWindow };
  }

  it("shows the newest messages first, before anything older is fetched", async () => {
    const d = makeDeps({ sessionId: SID });
    let release: () => void = () => {};
    const { c, getTranscriptWindow } = windowed(d);
    getTranscriptWindow.mockImplementationOnce(async () => ({
      chunk: userLine("newest"),
      start: 200,
      nextOffset: 300,
      hasMore: false,
    }));
    getTranscriptWindow.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          release = () => resolve({ chunk: userLine("middle"), start: 100, nextOffset: 200, hasMore: true });
        }),
    );
    await c.toggle("p_1");
    await vi.advanceTimersByTimeAsync(0);
    expect(texts(d)).toEqual(["newest"]);
    // The top of the chat is not on screen yet, so it must not claim to be.
    expect(
      d.wrapper.querySelector(".transcript-session-start")?.classList.contains("transcript-session-start--hidden"),
    ).toBe(true);
    expect(d.wrapper.querySelector(".transcript-earlier")).not.toBeNull();
    release();
    await vi.advanceTimersByTimeAsync(50);
  });

  it("then fills in older messages above, in order, up to the start", async () => {
    const d = makeDeps({ sessionId: SID });
    const { c, getTranscriptWindow } = windowed(d);
    await c.toggle("p_1");
    await vi.advanceTimersByTimeAsync(200);
    expect(texts(d)).toEqual(["oldest", "middle", "newest"]);
    expect(getTranscriptWindow.mock.calls.map((a) => a[2])).toEqual([undefined, 200, 100]);
    expect(
      d.wrapper.querySelector(".transcript-session-start")?.classList.contains("transcript-session-start--hidden"),
    ).toBe(false);
    expect(d.wrapper.querySelector(".transcript-earlier")).toBeNull();
  });

  it("keeps following new messages from where the first window ended", async () => {
    const d = makeDeps({
      sessionId: SID,
      getTranscript: vi.fn(async (_p: string, _s: string, offset: number) =>
        offset === 300 ? chunk(assistantLine("fresh reply"), 400) : chunk("", offset),
      ),
    });
    const { c } = windowed(d);
    await c.toggle("p_1");
    await vi.advanceTimersByTimeAsync(1100);
    expect(d.getTranscript).toHaveBeenCalledWith("proj", SID, 300);
    expect(texts(d)).toEqual(["oldest", "middle", "newest", "fresh reply"]);
  });

  it("does not build history for a pane that is not on screen", async () => {
    const d = makeDeps({ sessionId: SID });
    let visible = false;
    const { c, getTranscriptWindow } = windowed(d, () => visible);
    await c.toggle("p_1");
    await vi.advanceTimersByTimeAsync(3000);
    expect(texts(d)).toEqual(["newest"]);
    expect(getTranscriptWindow).toHaveBeenCalledTimes(1);
    visible = true;
    await vi.advanceTimersByTimeAsync(3000);
    expect(texts(d)).toEqual(["oldest", "middle", "newest"]);
  });

  it("stops filling in when the overlay is closed", async () => {
    const d = makeDeps({ sessionId: SID });
    const { c, getTranscriptWindow } = windowed(d, () => false);
    await c.toggle("p_1");
    await vi.advanceTimersByTimeAsync(10);
    await c.toggle("p_1");
    await vi.advanceTimersByTimeAsync(5000);
    expect(getTranscriptWindow).toHaveBeenCalledTimes(1);
  });

  it("a daemon without backward reads still loads the chat from the top", async () => {
    const d = makeDeps({
      sessionId: SID,
      getTranscript: vi.fn(async (_p: string, _s: string, offset: number) =>
        offset === 0 ? chunk(userLine("only"), 50) : chunk("", offset),
      ),
    });
    const c = makeController(d); // api has no getTranscriptWindow
    await c.toggle("p_1");
    await vi.advanceTimersByTimeAsync(0);
    expect(texts(d)).toEqual(["only"]);
    expect(d.wrapper.querySelector(".transcript-earlier")).toBeNull();
  });
});
