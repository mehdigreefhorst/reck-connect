// @vitest-environment jsdom
import { describe, it, expect, vi } from "vitest";
import type { PaneArtifact } from "@proto/proto";
import { isArtifactUrl, syncArtifactStrip } from "./artifact-strip";

/** An artifact link for a short test id. */
const url = (id: string) => `https://claude.ai/artifact/test-${id}`;

function art(id: string, title = id): PaneArtifact {
  return { url: url(id), title, updated_at: "2026-12-06T12:00:00Z" };
}

function titles(anchor: HTMLElement): string[] {
  return Array.from(anchor.querySelectorAll(".artifact-chip-title")).map((e) => e.textContent ?? "");
}

function setup() {
  const anchor = document.createElement("div");
  const onRemove = vi.fn();
  const open = vi.fn();
  return { anchor, onRemove, open, cb: { onRemove, open } };
}

describe("syncArtifactStrip", () => {
  it("shows nothing, and takes no room, while there are no artifacts", () => {
    const { anchor, cb } = setup();
    syncArtifactStrip(anchor, [], cb);
    expect(anchor.children).toHaveLength(0);
    expect(anchor.classList.contains("has-artifact-strip")).toBe(false);
  });

  it("shows one chip per artifact, in the given (newest first) order", () => {
    const { anchor, cb } = setup();
    syncArtifactStrip(anchor, [art("b", "Deploy plan"), art("a", "Usage dashboard")], cb);
    expect(anchor.querySelectorAll(".artifact-strip")).toHaveLength(1);
    expect(anchor.classList.contains("has-artifact-strip")).toBe(true);
    expect(titles(anchor)).toEqual(["Deploy plan", "Usage dashboard"]);
  });

  it("is idempotent: an unchanged list leaves the chips alone", () => {
    const { anchor, cb } = setup();
    const list = [art("b"), art("a")];
    syncArtifactStrip(anchor, list, cb);
    const first = anchor.querySelector(".artifact-chip");
    syncArtifactStrip(anchor, [art("b"), art("a")], cb);
    expect(anchor.querySelector(".artifact-chip")).toBe(first);
    expect(anchor.querySelectorAll(".artifact-strip")).toHaveLength(1);
  });

  it("repaints on a new order or title, and removes itself when emptied", () => {
    const { anchor, cb } = setup();
    syncArtifactStrip(anchor, [art("b"), art("a")], cb);
    syncArtifactStrip(anchor, [art("a", "A v2"), art("b")], cb);
    expect(titles(anchor)).toEqual(["A v2", "b"]);
    syncArtifactStrip(anchor, [], cb);
    expect(anchor.querySelector(".artifact-strip")).toBeNull();
    expect(anchor.classList.contains("has-artifact-strip")).toBe(false);
  });

  it("highlights a chip that arrives later, but none on the first paint", () => {
    const { anchor, cb } = setup();
    syncArtifactStrip(anchor, [art("a")], cb);
    expect(anchor.querySelectorAll(".artifact-chip-new")).toHaveLength(0);
    syncArtifactStrip(anchor, [art("b"), art("a")], cb);
    const fresh = anchor.querySelectorAll<HTMLElement>(".artifact-chip-new");
    expect(fresh).toHaveLength(1);
    expect(fresh[0].dataset.url).toBe(url("b"));
  });

  it("a click on a chip opens its link and nothing else", () => {
    const { anchor, cb, open, onRemove } = setup();
    syncArtifactStrip(anchor, [art("a")], cb);
    anchor.querySelector<HTMLButtonElement>(".artifact-chip-open")!.click();
    expect(open).toHaveBeenCalledWith(url("a"));
    expect(onRemove).not.toHaveBeenCalled();
  });

  it("the cross removes the chip's artifact without opening it", () => {
    const { anchor, cb, open, onRemove } = setup();
    const a = art("a");
    syncArtifactStrip(anchor, [a], cb);
    anchor.querySelector<HTMLButtonElement>(".artifact-chip-remove")!.click();
    expect(onRemove).toHaveBeenCalledWith(a);
    expect(open).not.toHaveBeenCalled();
  });

  it("clicks on the strip do not reach the pane under it", () => {
    const { anchor, cb } = setup();
    const paneClick = vi.fn();
    anchor.addEventListener("click", paneClick);
    syncArtifactStrip(anchor, [art("a")], cb);
    anchor.querySelector<HTMLButtonElement>(".artifact-chip-open")!.click();
    anchor.querySelector<HTMLButtonElement>(".artifact-chip-remove")!.click();
    anchor.querySelector<HTMLElement>(".artifact-strip")!.click();
    expect(paneClick).not.toHaveBeenCalled();
  });

  it("never shows a chip for a link that is not a claude.ai artifact", () => {
    const { anchor, cb } = setup();
    const bad: PaneArtifact[] = [
      { url: "javascript:alert(1)", title: "x", updated_at: "" },
      { url: "https://evil.example/artifact/a", title: "y", updated_at: "" },
      { url: "http://claude.ai/artifact/a", title: "z", updated_at: "" },
    ];
    syncArtifactStrip(anchor, bad, cb);
    expect(anchor.querySelector(".artifact-strip")).toBeNull();
    syncArtifactStrip(anchor, [...bad, art("ok")], cb);
    expect(titles(anchor)).toEqual(["ok"]);
  });

  it("a chip gathered from another chat shows its project tag and where it came from", () => {
    const { anchor, cb } = setup();
    syncArtifactStrip(anchor, [{ ...art("t", "Plan"), tag: "rc", tagHost: "local", from: "Reck / strip work" }, art("u", "Own")], cb);
    const tags = anchor.querySelectorAll<HTMLElement>(".artifact-chip-tag");
    expect(Array.from(tags).map((t) => t.textContent)).toEqual(["rc"]);
    expect(tags[0].dataset.host).toBe("local");
    expect(anchor.querySelector<HTMLElement>(".artifact-chip-open")!.title).toContain("from Reck / strip work");
    expect(titles(anchor)).toEqual(["Plan", "Own"]);
    // A tag that changes repaints the chip.
    syncArtifactStrip(anchor, [{ ...art("t", "Plan"), tag: "nx", from: "Nexa / x" }, art("u", "Own")], cb);
    expect(anchor.querySelector(".artifact-chip-tag")!.textContent).toBe("nx");
  });

  it("puts a title in as text, never as markup", () => {
    const { anchor, cb } = setup();
    syncArtifactStrip(anchor, [art("a", "<img src=x onerror=alert(1)>")], cb);
    expect(anchor.querySelector(".artifact-chip-title img")).toBeNull();
    expect(titles(anchor)).toEqual(["<img src=x onerror=alert(1)>"]);
  });

  it("keeps keyboard focus in the strip when a chip is removed", () => {
    const { anchor, cb } = setup();
    document.body.appendChild(anchor);
    syncArtifactStrip(anchor, [art("cccccc"), art("bbbbbb"), art("aaaaaa")], cb);
    anchor.querySelectorAll<HTMLElement>(".artifact-chip-remove")[1].focus();
    syncArtifactStrip(anchor, [art("cccccc"), art("aaaaaa")], cb);
    const active = document.activeElement as HTMLElement;
    expect(active.classList.contains("artifact-chip-open")).toBe(true);
    expect(active.closest<HTMLElement>(".artifact-chip")!.dataset.url).toBe(url("aaaaaa"));
    anchor.remove();
  });

  it("leaves the anchor's other children alone", () => {
    const { anchor, cb } = setup();
    const term = document.createElement("div");
    anchor.appendChild(term);
    syncArtifactStrip(anchor, [art("a")], cb);
    syncArtifactStrip(anchor, [], cb);
    expect(Array.from(anchor.children)).toEqual([term]);
  });
});

describe("isArtifactUrl", () => {
  it("accepts only https artifact pages on claude.ai", () => {
    expect(isArtifactUrl("https://claude.ai/artifact/abcdef")).toBe(true);
    expect(isArtifactUrl("https://claude.ai/public/artifacts/698e950d-fade-430c")).toBe(true);
    expect(isArtifactUrl("http://claude.ai/artifact/abcdef")).toBe(false);
    expect(isArtifactUrl("https://claude.ai/settings/account")).toBe(false);
    expect(isArtifactUrl("https://claude.ai/artifact/abcdef/extra")).toBe(false);
    expect(isArtifactUrl("https://user@claude.ai/artifact/abcdef")).toBe(false);
    expect(isArtifactUrl("https://claude.ai:8443/artifact/abcdef")).toBe(false);
    expect(isArtifactUrl("https://claude.ai.evil.example/artifact/abcdef")).toBe(false);
    expect(isArtifactUrl("file:///etc/passwd")).toBe(false);
    expect(isArtifactUrl(undefined)).toBe(false);
  });
});
