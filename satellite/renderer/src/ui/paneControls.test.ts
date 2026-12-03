// @vitest-environment jsdom
import { describe, it, expect, vi } from "vitest";
import * as paneControls from "./paneControls";
import {
  ensurePaneControls,
  ensureHistoryButton,
  setHistoryButtonActive,
  ensureKeepAwakeButton,
  setKeepAwakeButtonActive,
  ensureMicButton,
  ensureSummariesButton,
  setSummariesButtonActive,
} from "./paneControls";

describe("paneControls", () => {
  it("creates one .pane-controls child, idempotently", () => {
    const anchor = document.createElement("div");
    const a = ensurePaneControls(anchor);
    expect(a.classList.contains("pane-controls")).toBe(true);
    expect(anchor.children).toHaveLength(1);
    // Second call returns the SAME element (shared by all mounters).
    const b = ensurePaneControls(anchor);
    expect(b).toBe(a);
    expect(anchor.querySelectorAll(".pane-controls")).toHaveLength(1);
  });

  it("adds a single history button in the stack, idempotently, firing onToggle", () => {
    const anchor = document.createElement("div");
    const onToggle = vi.fn();
    const btn = ensureHistoryButton(anchor, { icon: "<svg></svg>", onToggle });
    expect(btn.classList.contains("pane-controls-history")).toBe(true);
    // Lives inside the stack.
    expect(ensurePaneControls(anchor).contains(btn)).toBe(true);
    // Idempotent — no duplicate.
    expect(ensureHistoryButton(anchor, { icon: "<svg></svg>", onToggle })).toBe(btn);
    expect(anchor.querySelectorAll(".pane-controls-history")).toHaveLength(1);
    btn.click();
    expect(onToggle).toHaveBeenCalledTimes(1);
  });

  it("reflects history-open state via aria-pressed and swaps the tooltip", () => {
    const anchor = document.createElement("div");
    const btn = ensureHistoryButton(anchor, { icon: "<svg></svg>", onToggle: vi.fn() });
    expect(btn.getAttribute("aria-pressed")).toBe("false");
    const idleTitle = btn.title;

    setHistoryButtonActive(anchor, true);
    expect(btn.getAttribute("aria-pressed")).toBe("true");
    expect(btn.title).toContain("Back to live terminal");

    setHistoryButtonActive(anchor, false);
    expect(btn.getAttribute("aria-pressed")).toBe("false");
    expect(btn.title).toBe(idleTitle);
  });

  it("only touches the anchor's own stack, not a nested overlay's", () => {
    const anchor = document.createElement("div");
    const btn = ensureHistoryButton(anchor, { icon: "<svg></svg>", onToggle: vi.fn() });
    // A transcript overlay mounts its own control stack INSIDE the wrapper —
    // its (button-less) stack must not shadow the wrapper's.
    const overlayRoot = document.createElement("div");
    anchor.appendChild(overlayRoot);
    ensurePaneControls(overlayRoot);

    setHistoryButtonActive(anchor, true);
    expect(btn.getAttribute("aria-pressed")).toBe("true");
    // No button under the overlay anchor — a silent no-op, never a throw.
    expect(() => setHistoryButtonActive(overlayRoot, false)).not.toThrow();
    expect(btn.getAttribute("aria-pressed")).toBe("true");
  });
});

describe("keep-awake control", () => {
  it("adds a single keep-awake button in the stack, idempotently, firing onToggle", () => {
    const anchor = document.createElement("div");
    const onToggle = vi.fn();
    const btn = ensureKeepAwakeButton(anchor, { icon: "<svg></svg>", onToggle });
    expect(btn.classList.contains("pane-controls-keep-awake")).toBe(true);
    expect(ensurePaneControls(anchor).contains(btn)).toBe(true);
    expect(ensureKeepAwakeButton(anchor, { icon: "<svg></svg>", onToggle })).toBe(btn);
    expect(anchor.querySelectorAll(".pane-controls-keep-awake")).toHaveLength(1);
    expect(btn.getAttribute("aria-pressed")).toBe("false");
    btn.click();
    expect(onToggle).toHaveBeenCalledTimes(1);
  });

  it("reflects the flag via aria-pressed and explains itself in the tooltip", () => {
    const anchor = document.createElement("div");
    const btn = ensureKeepAwakeButton(anchor, { icon: "<svg></svg>", onToggle: () => {} });
    const off = btn.title;
    expect(off).toMatch(/sleep/i);
    setKeepAwakeButtonActive(anchor, true);
    expect(btn.getAttribute("aria-pressed")).toBe("true");
    expect(btn.title).not.toBe(off);
    expect(btn.title).toMatch(/awake/i);
    setKeepAwakeButtonActive(anchor, false);
    expect(btn.getAttribute("aria-pressed")).toBe("false");
    expect(btn.title).toBe(off);
  });

  it("is a no-op on an anchor without the button", () => {
    const anchor = document.createElement("div");
    expect(() => setKeepAwakeButtonActive(anchor, true)).not.toThrow();
  });
});

describe("report-back control (retired)", () => {
  it("has no report-back button", () => {
    expect("ensureReportBackButton" in paneControls).toBe(false);
    expect("setReportBackButtonActive" in paneControls).toBe(false);
  });
});

describe("paneControls: one base button for the corner stack", () => {
  const icon = "<svg></svg>";
  const noop = () => undefined;

  it("every corner button is the shared .pane-control-btn", () => {
    const anchor = document.createElement("div");
    const all = [
      ensureHistoryButton(anchor, { icon, onToggle: noop }),
      ensureKeepAwakeButton(anchor, { icon, onToggle: noop }),
      ensureMicButton(anchor, { icon, onToggle: noop }),
      ensureSummariesButton(anchor, { icon, onToggle: noop }),
    ];
    for (const btn of all) {
      expect(btn.classList.contains("pane-control-btn")).toBe(true);
      expect(btn.type).toBe("button");
    }
  });

  it("styles hover and pressed once, on the base class, and for no single button", async () => {
    const css = await readStyles();
    expect(css).toMatch(/\.pane-control-btn:hover\s*\{[^}]*box-shadow/);
    expect(css).toMatch(/\.pane-control-btn\[aria-pressed="true"\]\s*\{[^}]*var\(--claude-orange\)/);
    expect(css).not.toMatch(/\.pane-controls-history:hover/);
    expect(css).not.toMatch(/\.pane-controls-keep-awake\[aria-pressed="true"\]\s*\{/);
  });

  it("search and text-to-speech sit above every button", async () => {
    const css = await readStyles();
    const order = (sel: string): number => {
      const m = css.match(new RegExp(`\\.pane-controls > \\${sel}\\s*\\{[^}]*order:\\s*(\\d+)`));
      if (!m) throw new Error(`no order rule for ${sel}`);
      return Number(m[1]);
    };
    const bars = Math.max(order(".reck-search-bar"), order(".tts-control-bar"));
    for (const sel of [
      ".pane-controls-mic",
      ".pane-controls-history",
      ".pane-controls-keep-awake",
      ".pane-controls-summaries",
    ]) {
      expect(order(sel)).toBeGreaterThan(bars);
    }
  });

  it("the summaries button is one toggle, last in the stack", async () => {
    const anchor = document.createElement("div");
    const onToggle = vi.fn();
    const btn = ensureSummariesButton(anchor, { icon, onToggle });
    expect(ensureSummariesButton(anchor, { icon, onToggle })).toBe(btn);
    expect(btn.classList.contains("pane-control-btn")).toBe(true);
    expect(btn.getAttribute("aria-pressed")).toBe("false");
    btn.click();
    expect(onToggle).toHaveBeenCalledTimes(1);
    setSummariesButtonActive(anchor, true);
    expect(btn.getAttribute("aria-pressed")).toBe("true");
    setSummariesButtonActive(anchor, false);
    expect(btn.getAttribute("aria-pressed")).toBe("false");
    const css = await readStyles();
    expect(css).toMatch(/\.pane-controls > \.pane-controls-summaries\s*\{\s*order:\s*6;/);
  });
});

async function readStyles(): Promise<string> {
  const fs = await import("node:fs/promises");
  const path = await import("node:path");
  const url = await import("node:url");
  const here = path.dirname(url.fileURLToPath(import.meta.url));
  return fs.readFile(path.join(here, "..", "styles.css"), "utf8");
}
