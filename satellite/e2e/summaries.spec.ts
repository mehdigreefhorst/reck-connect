import { test, expect } from "@playwright/test";
import type { ChatSummary } from "../../proto/proto";
import {
  installApp,
  mockChat as chat,
  mockProject as project,
  startMockDaemon,
  type MockDaemon,
} from "./mock-daemons";

// The summaries corner button and panel on a Claude pane, against the
// stand-in daemons.

const LOCAL = "local:e2e00001";
const A1 = chat("station", "alpha", "a1");

function history(n: number): ChatSummary[] {
  const base = Date.UTC(2026, 11, 3, 10, 0);
  return Array.from({ length: n }, (_, i) => ({
    at: new Date(base - i * 60_000).toISOString().replace(".000", ""),
    trigger: i === 0 ? "report" : "settle",
    outcome: i === 0 ? "finished" : "",
    kind: i === 3 ? "excerpt" : "summary",
    text: `Summary number ${i}.\nDecisions for you: none`,
  }));
}

let station: MockDaemon;
let local: MockDaemon;
test.afterEach(async () => {
  await station?.close();
  await local?.close();
});

test("summaries panel opens from the corner, pages older entries and runs Summarise now", async ({ page }) => {
  station = await startMockDaemon({
    machine: "station",
    projects: [project("alpha", "Alpha")],
    chats: [A1],
    summaries: { [A1.id]: history(25) },
  });
  local = await startMockDaemon({ machine: LOCAL, projects: [], chats: [] });
  await installApp(page, { station, local });
  await page.goto("/");
  await expect(page.locator(".rail")).toContainText("Alpha");

  const button = page.locator(".pane-terminal .pane-controls-summaries").first();
  await expect(button).toBeVisible();
  const chatListsBefore = station.requests.filter((r) => r.method === "GET" && r.path.split("?")[0] === "/chats").length;
  await button.click();
  const panel = page.locator(".summaries-panel");
  await expect(panel).toBeVisible();
  await expect(button).toHaveAttribute("aria-pressed", "true");
  const entries = panel.locator(".summaries-entry");
  // The latest alone, then the next nine.
  await expect(entries).toHaveCount(10);
  const firstLoads = station.requests.filter((r) => r.path.startsWith("/chats/summaries?"));
  expect(new URL(firstLoads[0].path, "http://x").searchParams.get("limit")).toBe("1");
  expect(new URL(firstLoads[1].path, "http://x").searchParams.get("limit")).toBe("9");
  expect(firstLoads[0].path).not.toContain("chat=");
  // Opening the panel does not list every chat.
  expect(station.requests.filter((r) => r.method === "GET" && r.path.split("?")[0] === "/chats").length).toBe(chatListsBefore);
  await expect(entries.first().locator(".summaries-text")).toHaveText("Summary number 0.\nDecisions for you: none");
  await expect(entries.first().locator(".summaries-outcome")).toHaveText("finished");
  await expect(entries.nth(3).locator(".summaries-excerpt")).toBeVisible();

  // Scrolling to the end loads older ones, ten at a time.
  const scrollToEnd = () =>
    panel.locator(".summaries-list").evaluate((el) => {
      el.scrollTop = el.scrollHeight;
      el.dispatchEvent(new Event("scroll"));
    });
  await scrollToEnd();
  await expect(entries).toHaveCount(20);
  const older = station.requests.filter((r) => r.path.startsWith("/chats/summaries?") && r.path.includes("limit=10"));
  expect(older[0]?.path).toContain("before=" + encodeURIComponent(history(25)[9].at));
  await scrollToEnd();
  await expect(entries).toHaveCount(25);

  // Summarise now: writing shows, then the new summary arrives on the next poll.
  await panel.locator(".summaries-now").click();
  await expect(panel.locator(".summaries-writing")).toHaveText("Writing summary…");
  expect(station.requests.some((r) => r.method === "POST" && r.path === "/chats/summaries/now")).toBe(true);
  await expect(entries.first().locator(".summaries-text")).toHaveText("Fresh summary.", { timeout: 10_000 });
  await expect(panel.locator(".summaries-writing")).toHaveCount(0);

  // Esc closes it; the button clicks open and close it again.
  await page.keyboard.press("Escape");
  await expect(panel).toHaveCount(0);
  await expect(button).toHaveAttribute("aria-pressed", "false");
  await button.click();
  await expect(panel).toBeVisible();
  await button.click();
  await expect(panel).toHaveCount(0);
  expect(station.unhandled.filter((r) => r.path.startsWith("/chats/summaries"))).toEqual([]);
});

// Wheel routing (#254): with the pointer over the panel only the summaries
// scroll; elsewhere on the pane the terminal scrolls as before.

/** A mouse-tracking TUI on the alternate screen, like Claude Code. */
const TUI_REPLAY = "\x1b[?1049h\x1b[?1000h\x1b[?1006hClaude";
/** A plain shell with scrollback. */
const SHELL_REPLAY = Array.from({ length: 200 }, (_, i) => `line ${i}`).join("\r\n");
const WHEEL_REPORT = /\x1b\[<6[45];/;

async function openPanelWith(page: import("@playwright/test").Page, paneReplay: string) {
  station = await startMockDaemon({
    machine: "station",
    projects: [project("alpha", "Alpha")],
    chats: [A1],
    summaries: { [A1.id]: history(10) },
    paneReplay,
  });
  local = await startMockDaemon({ machine: LOCAL, projects: [], chats: [] });
  await installApp(page, { station, local });
  await page.goto("/");
  await expect(page.locator(".rail")).toContainText("Alpha");
  const terminal = page.locator(".pane-terminal").first();
  await terminal.locator(".pane-controls-summaries").click();
  const list = page.locator(".summaries-panel .summaries-list");
  await expect(list.locator(".summaries-entry")).toHaveCount(10);
  // The list overflows, so there is something to scroll.
  expect(await list.evaluate((el) => el.scrollHeight > el.clientHeight)).toBe(true);
  return { terminal, list };
}

/** A point on the terminal well clear of the panel (left of it). */
async function overTerminal(terminal: import("@playwright/test").Locator) {
  const box = (await terminal.boundingBox())!;
  return { x: box.x + 40, y: box.y + box.height / 2 };
}

async function overList(list: import("@playwright/test").Locator) {
  const box = (await list.boundingBox())!;
  return { x: box.x + box.width / 2, y: box.y + box.height / 2 };
}

test("wheel over the summaries scrolls them, not the Claude pane beneath", async ({ page }) => {
  const { terminal, list } = await openPanelWith(page, TUI_REPLAY);
  const wheelReports = () => station.paneInputs.filter((s) => WHEEL_REPORT.test(s)).length;

  const l = await overList(list);
  await page.mouse.move(l.x, l.y);
  await page.mouse.wheel(0, 120);
  await expect.poll(() => list.evaluate((el) => el.scrollTop)).toBeGreaterThan(0);
  // Give a stray report time to arrive before asserting there was none.
  await page.waitForTimeout(200);
  expect(wheelReports()).toBe(0);

  // Elsewhere on the pane the wheel still reaches the TUI, and the list stays put.
  const before = await list.evaluate((el) => el.scrollTop);
  const t = await overTerminal(terminal);
  await page.mouse.move(t.x, t.y);
  await page.mouse.wheel(0, -120);
  await expect.poll(wheelReports).toBeGreaterThan(0);
  expect(await list.evaluate((el) => el.scrollTop)).toBe(before);
});

// Regression guard: a shell pane never remapped the wheel, so this also
// passes on main. The bug (#254) is the mouse-tracking case above.
test("regression guard: wheel over the summaries leaves a shell pane's scrollback where it is", async ({ page }) => {
  const { terminal, list } = await openPanelWith(page, SHELL_REPLAY);
  const viewport = terminal.locator(".xterm-viewport");
  await expect.poll(() => viewport.evaluate((el) => el.scrollTop)).toBeGreaterThan(0);
  const bottom = await viewport.evaluate((el) => el.scrollTop);

  // Scroll the list a little, then wheel up past its top: the overscroll
  // must not carry on into the terminal.
  await list.evaluate((el) => { el.scrollTop = 80; });
  const l = await overList(list);
  await page.mouse.move(l.x, l.y);
  await page.mouse.wheel(0, -2000);
  await expect.poll(() => list.evaluate((el) => el.scrollTop)).toBe(0);
  await page.waitForTimeout(200);
  expect(await viewport.evaluate((el) => el.scrollTop)).toBe(bottom);

  // Over the terminal the wheel scrolls its scrollback, and not the list.
  const t = await overTerminal(terminal);
  await page.mouse.move(t.x, t.y);
  await page.mouse.wheel(0, -300);
  await expect.poll(() => viewport.evaluate((el) => el.scrollTop)).toBeLessThan(bottom);
  expect(await list.evaluate((el) => el.scrollTop)).toBe(0);
});
