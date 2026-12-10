// The Reck windows as saved for the next start (#332). Pure: what comes
// from the settings file is checked here, and a window whose screen is
// gone is moved to one that is there.

import { checkContent, NOTHING, sameContent, type WindowContent } from "./registry";

export interface Rect {
  x: number;
  y: number;
  width: number;
  height: number;
}

/** A window's own view settings (sidebar, Orchestrate layout); the renderer checks them. */
export type WindowView = Record<string, unknown> | null;

export interface SavedWindow {
  content: WindowContent;
  bounds: Rect;
  fullScreen: boolean;
  view: WindowView;
}

const MAX_WINDOWS = 12;
const MAX_VIEW_CHARS = 10_000;
/** How much of a window's top must be on a screen to be grabbed. */
const GRAB_WIDTH = 120;
const GRAB_HEIGHT = 40;

/** The saved windows that make sense; none when the list is damaged. */
export function parseWindows(raw: unknown): SavedWindow[] {
  if (!Array.isArray(raw)) return [];
  const out: SavedWindow[] = [];
  for (const entry of raw) {
    if (out.length === MAX_WINDOWS) break;
    const w = parseWindow(entry);
    if (!w) continue;
    const taken = w.content.kind !== "none" && out.some((o) => sameContent(o.content, w.content));
    out.push(taken ? { ...w, content: NOTHING } : w);
  }
  return out;
}

function parseWindow(raw: unknown): SavedWindow | null {
  if (typeof raw !== "object" || raw === null) return null;
  const r = raw as Record<string, unknown>;
  const content = checkContent(r.content);
  const bounds = parseRect(r.bounds);
  if (!content || !bounds) return null;
  return { content, bounds, fullScreen: r.fullScreen === true, view: checkView(r.view) };
}

function parseRect(raw: unknown): Rect | null {
  if (typeof raw !== "object" || raw === null) return null;
  const { x, y, width, height } = raw as Record<string, unknown>;
  if (![x, y, width, height].every((n) => Number.isFinite(n))) return null;
  const r = { x, y, width, height } as Rect;
  return r.width > 0 && r.height > 0 ? r : null;
}

export function checkView(raw: unknown): WindowView {
  if (typeof raw !== "object" || raw === null || Array.isArray(raw)) return null;
  return JSON.stringify(raw).length <= MAX_VIEW_CHARS ? (raw as Record<string, unknown>) : null;
}

/** Where to open a window, given the screens' usable areas (the first is the main one). */
export function placeOn(bounds: Rect, screens: readonly Rect[]): Rect {
  const main = screens[0];
  if (!main || screens.some((s) => canGrab(bounds, s))) return bounds;
  const width = Math.min(bounds.width, main.width);
  const height = Math.min(bounds.height, main.height);
  return {
    x: main.x + Math.round((main.width - width) / 2),
    y: main.y + Math.round((main.height - height) / 2),
    width,
    height,
  };
}

function canGrab(b: Rect, s: Rect): boolean {
  const across = Math.min(b.x + b.width, s.x + s.width) - Math.max(b.x, s.x);
  // A little above the screen is fine: macOS pushes it under the menu bar.
  return across >= GRAB_WIDTH && b.y >= s.y - GRAB_HEIGHT && b.y <= s.y + s.height - GRAB_HEIGHT;
}
