// The artifact strip: a thin row of chips along the bottom edge of a
// Claude chat's pane, one per Claude artifact the chat published, newest
// first. A click opens the artifact in the browser, so a link that has
// scrolled away in the chat stays one click away.
//
// One component for every surface that shows a pane (the docked pane
// wrapper and the popout body). `anchor` is that surface's positioned
// box; while the strip is shown it carries `has-artifact-strip`, which is
// what makes the terminal inside it give up the strip's height
// (styles.css). The strip takes no room while the chat has no artifacts.

import type { PaneArtifact } from "@proto/proto";
import { isWebUrl, openWebUrl } from "@client-core/terminal/web-link";
import { iconArtifact, iconClose } from "./icons";

const STRIP_CLASS = "artifact-strip";
const ANCHOR_CLASS = "has-artifact-strip";
const NEW_CLASS = "artifact-chip-new";
/** The only pages a chip may open. The daemon accepts the same and no others. */
const ARTIFACT_HOST = "claude.ai";
const ARTIFACT_PATH = /^\/(?:public\/)?artifacts?\/[A-Za-z0-9_-]{6,64}$/;

/**
 * One chip. A chat's own strip shows its artifacts as they are; the
 * orchestrator's strip gathers those of many chats and says where each
 * came from.
 */
export interface StripArtifact extends PaneArtifact {
  /** A short project tag shown on the chip (the mini rail's initials). */
  tag?: string;
  /** The machine the tagged chat runs on: a Mac chat's tag is outlined orange, as on its tab. */
  tagHost?: string;
  /** Where it came from, for the tooltip: "<project> / <chat>". */
  from?: string;
}

export interface ArtifactStripCallbacks {
  /** The user clicked a chip's cross. */
  onRemove(artifact: StripArtifact): void;
  /** Opens a chip's link. Default: the default browser. */
  open?: (url: string) => void;
}

/** True for an https link to an artifact page on claude.ai. */
export function isArtifactUrl(url: unknown): url is string {
  if (!isWebUrl(url)) return false;
  const parsed = new URL(url);
  return (
    parsed.protocol === "https:" &&
    parsed.host === ARTIFACT_HOST &&
    parsed.username === "" &&
    parsed.password === "" &&
    ARTIFACT_PATH.test(parsed.pathname)
  );
}

function findStrip(anchor: HTMLElement): HTMLElement | null {
  for (const child of Array.from(anchor.children)) {
    if (child.classList.contains(STRIP_CLASS)) return child as HTMLElement;
  }
  return null;
}

/** What the strip shows, as one string: skip a repaint when unchanged. */
function signature(artifacts: readonly StripArtifact[]): string {
  return JSON.stringify(artifacts.map((a) => [a.url, a.title, a.tag ?? "", a.tagHost ?? "", a.from ?? ""]));
}

function buildChip(artifact: StripArtifact, cb: ArtifactStripCallbacks, fresh: boolean): HTMLElement {
  const chip = document.createElement("div");
  chip.className = "artifact-chip";
  chip.setAttribute("role", "listitem");
  chip.dataset.url = artifact.url;
  if (fresh) chip.classList.add(NEW_CLASS);

  const open = document.createElement("button");
  open.type = "button";
  open.className = "artifact-chip-open";
  open.title = [artifact.title, artifact.from ? `from ${artifact.from}` : "", artifact.url]
    .filter(Boolean)
    .join("\n");
  const icon = document.createElement("span");
  icon.className = "artifact-chip-icon";
  icon.innerHTML = iconArtifact;
  const label = document.createElement("span");
  label.className = "artifact-chip-title";
  label.textContent = artifact.title;
  if (artifact.tag) {
    const tag = document.createElement("span");
    tag.className = "artifact-chip-tag";
    tag.textContent = artifact.tag;
    if (artifact.tagHost) tag.dataset.host = artifact.tagHost;
    open.append(icon, tag, label);
  } else {
    open.append(icon, label);
  }
  open.addEventListener("click", (e) => {
    e.stopPropagation();
    if (isArtifactUrl(artifact.url)) (cb.open ?? openWebUrl)(artifact.url);
  });

  // The cross sits on the chip's top-right corner, outside the flow, so
  // showing it on hover changes neither the chip's size nor its spacing.
  const remove = document.createElement("button");
  remove.type = "button";
  remove.className = "artifact-chip-remove";
  remove.title = "Remove from this strip (the artifact itself stays)";
  remove.setAttribute("aria-label", `Remove ${artifact.title} from the strip`);
  remove.innerHTML = iconClose;
  remove.addEventListener("click", (e) => {
    e.stopPropagation();
    cb.onRemove(artifact);
  });

  chip.append(open, remove);
  return chip;
}

/**
 * Make `anchor`'s strip show `artifacts` (newest first). Creates the strip
 * when there is something to show and removes it when there is not.
 * Idempotent: an unchanged list leaves the DOM alone, so the strip keeps
 * its scroll position and hover state across the poll.
 */
export function syncArtifactStrip(
  anchor: HTMLElement,
  artifacts: readonly StripArtifact[],
  cb: ArtifactStripCallbacks,
): void {
  const shown = artifacts.filter((a) => isArtifactUrl(a.url));
  let strip = findStrip(anchor);
  if (shown.length === 0) {
    strip?.remove();
    anchor.classList.remove(ANCHOR_CLASS);
    return;
  }
  const sig = signature(shown);
  if (strip && strip.dataset.sig === sig) return;

  // A chip that was not there on the last paint is highlighted once. On
  // the first paint nothing is new: the strip is being restored.
  const before = strip
    ? new Set(Array.from(strip.children).map((c) => (c as HTMLElement).dataset.url ?? ""))
    : null;
  if (!strip) {
    strip = document.createElement("div");
    strip.className = STRIP_CLASS;
    strip.setAttribute("role", "list");
    strip.setAttribute("aria-label", "Artifacts from this chat");
    // A mouse wheel scrolls the row sideways; a trackpad already does.
    strip.addEventListener(
      "wheel",
      (e) => {
        const el = e.currentTarget as HTMLElement;
        if (e.deltaX !== 0 || el.scrollWidth <= el.clientWidth) return;
        el.scrollLeft += e.deltaY;
        e.preventDefault();
        markOverflow(el);
      },
      { passive: false },
    );
    // Fade the edge that has more chips past it, so a scrolled row says so.
    const row = strip;
    row.addEventListener("scroll", () => markOverflow(row), { passive: true });
    if (typeof ResizeObserver !== "undefined") {
      new ResizeObserver(() => markOverflow(row)).observe(row);
    }
    // The strip is its own surface: a press or click on it, also between
    // two chips, must not reach the pane under it (which would focus the
    // pane, or resume a sleeping chat's card).
    strip.addEventListener("mousedown", (e) => e.stopPropagation());
    strip.addEventListener("click", (e) => e.stopPropagation());
    anchor.appendChild(strip);
    anchor.classList.add(ANCHOR_CLASS);
  }
  strip.dataset.sig = sig;
  const focused = focusedChipIndex(strip);
  strip.replaceChildren(
    ...shown.map((a) => buildChip(a, cb, before !== null && !before.has(a.url))),
  );
  if (focused >= 0) {
    // A repaint replaces the chips: keep keyboard focus in the strip, on
    // the chip now at that place (after a removal, the next one).
    const next = strip.children[Math.min(focused, strip.children.length - 1)];
    next?.querySelector<HTMLElement>(".artifact-chip-open")?.focus();
  } else if (before !== null && shown.some((a) => !before.has(a.url))) {
    // A new chip arrives on the left: bring it into view.
    strip.scrollLeft = 0;
  }
  markOverflow(strip);
}

/** Mark which ends of the row have chips scrolled out of view. */
function markOverflow(strip: HTMLElement): void {
  const room = strip.scrollWidth - strip.clientWidth;
  strip.classList.toggle("artifact-strip-more-left", room > 1 && strip.scrollLeft > 1);
  strip.classList.toggle("artifact-strip-more-right", room > 1 && strip.scrollLeft < room - 1);
}

/** Which chip holds keyboard focus, or -1. */
function focusedChipIndex(strip: HTMLElement): number {
  const active = document.activeElement;
  if (!active || !strip.contains(active)) return -1;
  return Array.from(strip.children).findIndex((chip) => chip.contains(active));
}
